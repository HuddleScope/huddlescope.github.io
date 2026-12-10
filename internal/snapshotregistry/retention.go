package snapshotregistry

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// DefaultRetention is the issue #455 policy: keep 14 days of generations.
// The window runs from the generation (committed data time), not from the
// wall-clock push time, and is applied by the application — GHCR has no
// native TTL for container packages.
const DefaultRetention = 14 * 24 * time.Hour

// CleanupItem is one package version the retention policy proposes to
// delete, with the evidence behind the decision.
type CleanupItem struct {
	VersionID    int64
	Digest       string
	GenerationID string
	GeneratedAt  time.Time
	DataAsOf     time.Time
	ExpiresAt    time.Time
	Tags         []string
	Age          time.Duration
	Reason       string
}

// CleanupFailure records a version whose deletion could not be confirmed.
type CleanupFailure struct {
	VersionID int64
	Err       error
}

// CleanupReport is the outcome of one cleanup run. Dry runs (the default)
// plan only; apply runs delete and then verify every deletion against a
// fresh version listing. Deletions that are accepted but not yet visible as
// gone are reported as pending (GHCR's blob GC is asynchronous).
type CleanupReport struct {
	DryRun       bool
	Retention    time.Duration
	Scanned      int
	Candidates   []CleanupItem
	Deleted      []int64
	Pending      []int64
	Failures     []CleanupFailure
	VerifiedGone []int64
}

// OK reports whether the run had no unconfirmed deletions.
func (r CleanupReport) OK() bool { return len(r.Failures) == 0 }

// Cleanup applies the 14-day retention policy to the one dedicated snapshot
// package. It is scoped to that package by construction: the client it is
// handed was built for ghcr.io/<this package>, and unrelated packages and
// CLI images are never touched.
//
// Rules:
//   - Age is measured from the generation (data-as-of when the manifest is
//     readable, otherwise the version's created-at), and a version is a
//     candidate only when its age strictly exceeds the window.
//   - A version whose hard expiry annotation has not passed yet is always
//     protected: in-flight consumers within the hard expiry rules are never
//     cut off, whatever the age says.
//   - Tagged and untagged manifests are both considered: a version is the
//     unit of deletion (manifest + tags); shared blobs are reclaimed by the
//     registry's asynchronous GC.
//   - Manual and scheduled runs are dry-run by default: apply=true is the
//     only path that deletes. Failures are reported per version so an alert
//     can fire on any unconfirmed deletion.
func Cleanup(ctx context.Context, reg Registry, now time.Time, retention time.Duration, apply bool) (*CleanupReport, error) {
	if retention <= 0 {
		retention = DefaultRetention
	}
	versions, err := reg.ListVersions(ctx)
	if err != nil {
		return nil, fmt.Errorf("snapshotregistry: list versions: %w", err)
	}
	report := &CleanupReport{DryRun: !apply, Retention: retention, Scanned: len(versions)}

	byID := map[int64]Version{}
	for _, v := range versions {
		byID[v.ID] = v
	}

	for _, v := range versions {
		item, keep := classifyVersion(ctx, reg, v, now, retention)
		if keep {
			continue
		}
		report.Candidates = append(report.Candidates, item)
	}

	if !apply {
		return report, nil
	}

	// Apply: delete each candidate, then verify against a fresh listing.
	deletedSet := map[int64]bool{}
	for _, item := range report.Candidates {
		if err := reg.DeleteVersion(ctx, item.VersionID); err != nil {
			if errors.Is(err, ErrNotFound) {
				// Already gone (racing operator or previous run): verified.
				report.VerifiedGone = append(report.VerifiedGone, item.VersionID)
				continue
			}
			report.Failures = append(report.Failures, CleanupFailure{VersionID: item.VersionID, Err: err})
			continue
		}
		deletedSet[item.VersionID] = true
		report.Deleted = append(report.Deleted, item.VersionID)
	}

	fresh, err := reg.ListVersions(ctx)
	if err != nil {
		// Deletions were requested but their visibility cannot be confirmed:
		// report the run as failed so the alert fires (never silent).
		report.Failures = append(report.Failures, CleanupFailure{VersionID: 0, Err: fmt.Errorf("verify deletion: %w", err)})
		return report, nil
	}
	stillListed := map[int64]bool{}
	for _, v := range fresh {
		if _, known := byID[v.ID]; known {
			stillListed[v.ID] = true // still listed: deletion not yet visible
		}
	}
	for _, id := range report.Deleted {
		if stillListed[id] {
			report.Pending = append(report.Pending, id) // accepted, GC pending
		} else {
			report.VerifiedGone = append(report.VerifiedGone, id)
		}
	}
	// Any candidate still listed after apply that was NOT deleted due to an
	// error is already captured in Failures; nothing else to do.
	return report, nil
}

// classifyVersion decides whether a version is a deletion candidate. The
// second return value is true when the version must be kept.
func classifyVersion(ctx context.Context, reg Registry, v Version, now time.Time, retention time.Duration) (CleanupItem, bool) {
	item := CleanupItem{
		VersionID: v.ID,
		Digest:    v.Name,
		Tags:      append([]string(nil), v.Tags...),
	}
	// Issue #457 (SNAP-08): the deployed binding record lives in this same
	// package as a dedicated OCI metadata record. It is the one record that
	// must outlive every artifact window: retention never touches it.
	for _, tag := range v.Tags {
		if tag == BindingRef {
			item.Reason = "deployed binding record (never a retention candidate)"
			return item, true
		}
	}
	// Generation time: prefer the trusted producer annotations when the
	// version's manifest is readable; fall back to created-at otherwise.
	genTime := v.CreatedAt
	source := "version created-at"
	if len(v.Name) > len("sha256:") && v.Name[:7] == "sha256:" {
		// Best-effort manifest read for the annotations; a failure here is
		// not fatal (the created-at fallback still applies the window).
		if data, mediaType, err := reg.GetManifest(ctx, v.Name); err == nil {
			if mediaType != "" && mediaType != ManifestMediaType {
				// A non-artifact record (the binding): never a candidate.
				item.Reason = "non-artifact record (never a retention candidate)"
				return item, true
			}
			if producer, _, perr := ParseManifest(data); perr == nil {
				genTime = producer.DataAsOf
				item.GenerationID = producer.GenerationID
				item.GeneratedAt = producer.GeneratedAt
				item.ExpiresAt = producer.ExpiresAt
				source = "manifest data-as-of"
			}
		}
	}
	item.DataAsOf = genTime
	item.Age = now.Sub(genTime)

	// Hard-expiry protection: an artifact whose expiry has not passed yet
	// is still inside the validity window for in-flight consumers.
	if !item.ExpiresAt.IsZero() && item.ExpiresAt.After(now) {
		return item, true
	}
	if item.Age <= retention {
		return item, true
	}
	item.Reason = fmt.Sprintf("generation age %s (from %s) exceeds retention %s", item.Age.Truncate(time.Second), source, retention)
	return item, false
}
