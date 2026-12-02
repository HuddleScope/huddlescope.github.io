package rss

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

// CooldownFile is a small local JSON file that remembers Retry-After and
// denial cooldowns observed by manual feed diagnostics (issue #329), so a
// repeated `ingest sources check` sends no request to a source, or to a
// host, before the publisher allows it. It never touches the shared
// database; ingestion persists its cooldowns in source health instead.
//
// A missing file is an empty store. An unreadable or corrupt file is an
// error: callers must not send a request when they cannot tell whether a
// cooldown is running.
type CooldownFile struct {
	Path string
}

// CooldownEntry is one active cooldown.
type CooldownEntry struct {
	Until  time.Time         `json:"until"`
	Reason domain.FeedReason `json:"reason"`
}

// Cooldown scopes.
const (
	CooldownScopeSource = "source"
	CooldownScopeHost   = "host"
)

type cooldownDoc struct {
	Version int                      `json:"version"`
	Sources map[string]CooldownEntry `json:"sources"`
	Hosts   map[string]CooldownEntry `json:"hosts"`
}

// DefaultCooldownFile returns the per-user default location
// (<user cache dir>/huddlescope/feed-cooldowns.json).
func DefaultCooldownFile() (string, error) {
	dir, err := os.UserCacheDir()
	if err != nil {
		return "", fmt.Errorf("resolve user cache dir: %w", err)
	}
	return filepath.Join(dir, "huddlescope", "feed-cooldowns.json"), nil
}

func (c CooldownFile) load() (cooldownDoc, error) {
	doc := cooldownDoc{Version: 1, Sources: map[string]CooldownEntry{}, Hosts: map[string]CooldownEntry{}}
	raw, err := os.ReadFile(c.Path)
	if errors.Is(err, fs.ErrNotExist) {
		return doc, nil
	}
	if err != nil {
		return doc, fmt.Errorf("read cooldown file: %w", err)
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return doc, fmt.Errorf("parse cooldown file %s: %w", c.Path, err)
	}
	if doc.Sources == nil {
		doc.Sources = map[string]CooldownEntry{}
	}
	if doc.Hosts == nil {
		doc.Hosts = map[string]CooldownEntry{}
	}
	return doc, nil
}

// Active returns the longest cooldown running at now for the source or its
// host, and the scope it applies to.
func (c CooldownFile) Active(sourceID, host string, now time.Time) (CooldownEntry, string, bool, error) {
	doc, err := c.load()
	if err != nil {
		return CooldownEntry{}, "", false, err
	}
	var (
		best  CooldownEntry
		scope string
	)
	if e, ok := doc.Sources[sourceID]; ok && now.Before(e.Until) {
		best, scope = e, CooldownScopeSource
	}
	if e, ok := doc.Hosts[strings.ToLower(host)]; ok && now.Before(e.Until) && e.Until.After(best.Until) {
		best, scope = e, CooldownScopeHost
	}
	return best, scope, scope != "", nil
}

// Record stores a cooldown for the source and, when hostWide, for its host.
// An existing longer cooldown is kept; expired entries are pruned. The file
// is replaced atomically and readable by its owner only.
func (c CooldownFile) Record(sourceID, host string, e CooldownEntry, hostWide bool, now time.Time) error {
	doc, err := c.load()
	if err != nil {
		return err
	}
	for k, v := range doc.Sources {
		if !now.Before(v.Until) {
			delete(doc.Sources, k)
		}
	}
	for k, v := range doc.Hosts {
		if !now.Before(v.Until) {
			delete(doc.Hosts, k)
		}
	}
	e.Until = e.Until.UTC()
	if cur, ok := doc.Sources[sourceID]; !ok || e.Until.After(cur.Until) {
		doc.Sources[sourceID] = e
	}
	if hostWide && host != "" {
		key := strings.ToLower(host)
		if cur, ok := doc.Hosts[key]; !ok || e.Until.After(cur.Until) {
			doc.Hosts[key] = e
		}
	}
	return c.write(doc)
}

func (c CooldownFile) write(doc cooldownDoc) error {
	dir := filepath.Dir(c.Path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create cooldown dir: %w", err)
	}
	raw, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return fmt.Errorf("encode cooldown file: %w", err)
	}
	tmp, err := os.CreateTemp(dir, ".feed-cooldowns-*.json")
	if err != nil {
		return fmt.Errorf("write cooldown file: %w", err)
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	if _, err := tmp.Write(append(raw, '\n')); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write cooldown file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("write cooldown file: %w", err)
	}
	if err := os.Rename(tmp.Name(), c.Path); err != nil {
		return fmt.Errorf("replace cooldown file: %w", err)
	}
	return nil
}
