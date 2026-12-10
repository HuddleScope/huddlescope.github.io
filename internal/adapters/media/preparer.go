package media

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sync"
	"time"

	"github.com/HuddleScope/huddlescope.github.io/internal/domain"
)

// Options configures a Preparer.
type Options struct {
	// OutDir receives the variant files of this export (<OutDir>/<hash>.<ext>,
	// published as media/<hash>.<ext>). Files of earlier exports that this
	// one does not use are removed by Finish.
	OutDir string
	// CacheDir, when set, keeps prepared variants between runs for sources
	// whose policy permits caching.
	CacheDir string
	// UserAgent is the honest HuddleScope identity sent with downloads.
	UserAgent string
	Policy    domain.MediaPolicy
	// Now is the clock (tests); time.Now when nil.
	Now func() time.Time
}

// Preparer implements domain.ImagePreparer.
type Preparer struct {
	opts  Options
	fetch *fetcher
	cache *cache
	now   func() time.Time

	mu       sync.Mutex
	memo     map[string]*domain.StoryImage // by image URL; nil = omitted
	decided  map[string]bool
	written  map[string]bool // variant file names written or confirmed
	used     map[string]bool // cache keys used by this run
	deadline time.Time
	report   domain.MediaReport
}

var _ domain.ImagePreparer = (*Preparer)(nil)

// NewPreparer creates a preparer. The policy must be valid.
func NewPreparer(opts Options) (*Preparer, error) {
	if opts.OutDir == "" {
		return nil, fmt.Errorf("media: output directory is required")
	}
	if err := opts.Policy.Validate(); err != nil {
		return nil, fmt.Errorf("media: %w", err)
	}
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	p := &Preparer{
		opts:    opts,
		fetch:   newFetcher(opts.UserAgent, opts.Policy),
		now:     now,
		memo:    map[string]*domain.StoryImage{},
		decided: map[string]bool{},
		written: map[string]bool{},
		used:    map[string]bool{},
		report:  domain.MediaReport{Enabled: true, BudgetBytes: opts.Policy.BudgetBytes},
	}
	if opts.CacheDir != "" {
		p.cache = &cache{dir: opts.CacheDir}
	}
	return p, nil
}

// job is the outcome of preparing one new image.
type job struct {
	req       domain.ImagePrepareRequest
	key       string
	result    processed
	err       error
	cacheHit  bool
	download  int64
	downloads int
}

// Prepare implements domain.ImagePreparer. New images are downloaded and
// processed concurrently, then accepted one by one in request order, so the
// image limit and the media budget go to the first (highest-ranked) stories
// and the outcome does not depend on scheduling.
func (p *Preparer) Prepare(ctx context.Context, reqs []domain.ImagePrepareRequest) []*domain.StoryImage {
	start := p.now()
	p.mu.Lock()
	if p.deadline.IsZero() {
		p.deadline = start.Add(p.opts.Policy.TotalTimeout)
	}
	deadline := p.deadline
	var pending []*job
	queued := map[string]bool{}
	for _, r := range reqs {
		if p.decided[r.Image.URL] || queued[r.Image.URL] {
			continue
		}
		queued[r.Image.URL] = true
		pending = append(pending, &job{req: r})
	}
	p.mu.Unlock()

	ctx, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()
	p.run(ctx, pending)

	p.mu.Lock()
	defer p.mu.Unlock()
	for _, j := range pending {
		p.accept(j)
	}
	out := make([]*domain.StoryImage, len(reqs))
	for i, r := range reqs {
		if img := p.memo[r.Image.URL]; img != nil {
			c := *img
			c.Variants = append([]domain.ImageVariant(nil), img.Variants...)
			out[i] = &c
		}
	}
	p.report.DurationMS += p.now().Sub(start).Milliseconds()
	return out
}

// run prepares the jobs with bounded concurrency.
func (p *Preparer) run(ctx context.Context, jobs []*job) {
	sem := make(chan struct{}, p.opts.Policy.Concurrency)
	var wg sync.WaitGroup
	for _, j := range jobs {
		wg.Add(1)
		sem <- struct{}{}
		go func(j *job) {
			defer wg.Done()
			defer func() { <-sem }()
			p.prepareOne(ctx, j)
		}(j)
	}
	wg.Wait()
}

func (p *Preparer) prepareOne(ctx context.Context, j *job) {
	j.key = cacheKey(j.req, p.opts.Policy)
	if j.req.Policy.Cache {
		if res, ok := p.cache.get(j.key, j.req, p.opts.Policy, p.now()); ok {
			j.result, j.cacheHit = res, true
			return
		}
	}
	if err := ctx.Err(); err != nil {
		j.err = omit(domain.MediaOmitTimeout, "media time budget exhausted")
		return
	}
	ctx, cancel := context.WithTimeout(ctx, p.opts.Policy.Timeout)
	defer cancel()
	j.downloads = 1
	data, format, err := p.fetch.fetch(ctx, j.req.Image.URL, j.req.Policy.AllowedHosts)
	if err != nil {
		j.err = err
		return
	}
	j.download = int64(len(data))
	j.result, j.err = process(data, format, j.req.Policy, p.opts.Policy)
}

// accept applies the limits to a prepared job in request order, writes its
// files and records the outcome. Called with p.mu held.
func (p *Preparer) accept(j *job) {
	url := j.req.Image.URL
	p.decided[url] = true
	p.report.Requested++
	p.report.Downloads += j.downloads
	p.report.DownloadedBytes += j.download
	reason := ""
	switch {
	case j.err != nil:
		reason = reasonOf(j.err)
	case p.report.Prepared >= p.opts.Policy.MaxImages:
		reason = domain.MediaOmitImageLimit
	case p.report.GeneratedBytes+j.result.totalBytes() > p.opts.Policy.BudgetBytes:
		reason = domain.MediaOmitBudget
	default:
		if err := p.write(j.result); err != nil {
			reason = domain.MediaOmitWrite
		}
	}
	if reason != "" {
		if p.report.Omitted == nil {
			p.report.Omitted = map[string]int{}
		}
		p.report.Omitted[reason]++
		p.memo[url] = nil
		return
	}
	if j.cacheHit {
		p.report.CacheHits++
	} else if j.req.Policy.Cache {
		p.cache.put(j.key, j.req, j.result, p.now())
	}
	if j.req.Policy.Cache {
		p.used[j.key] = true
	}
	img := j.req.Image
	img.Delivery = domain.StoryImageLocal
	img.Width, img.Height = j.result.width, j.result.height
	img.Variants = nil
	for _, f := range j.result.files {
		img.Variants = append(img.Variants, f.variant)
	}
	p.report.Prepared++
	p.report.Variants += len(j.result.files)
	p.report.GeneratedBytes += j.result.totalBytes()
	p.memo[url] = &img
}

// write stores the variant files in OutDir (temp file + rename). A file
// that already exists with the same content is kept as is.
func (p *Preparer) write(res processed) error {
	if err := os.MkdirAll(p.opts.OutDir, 0o750); err != nil {
		return err
	}
	for _, f := range res.files {
		name := filepath.Base(f.variant.Path)
		dest := filepath.Join(p.opts.OutDir, name)
		if existing, err := readCapped(dest, domain.MaxVariantBytes); err == nil && bytes.Equal(existing, f.data) {
			p.written[name] = true
			continue
		}
		tmp, err := os.CreateTemp(p.opts.OutDir, ".variant-*")
		if err != nil {
			return err
		}
		_, werr := tmp.Write(f.data)
		cerr := tmp.Close()
		if werr != nil || cerr != nil {
			_ = os.Remove(tmp.Name())
			return fmt.Errorf("write %s: %v %v", name, werr, cerr)
		}
		// Public static site content: world-readable like the rest of the
		// Pages artifact.
		if err := os.Chmod(tmp.Name(), 0o644); err != nil { // #nosec G302 -- public static site content
			_ = os.Remove(tmp.Name())
			return err
		}
		if err := os.Rename(tmp.Name(), dest); err != nil {
			_ = os.Remove(tmp.Name())
			return err
		}
		p.written[name] = true
	}
	return nil
}

var variantFileRe = regexp.MustCompile(`^[0-9a-f]{32}\.(jpg|png)$`)

// Finish removes variant files of earlier exports that this one did not
// use, and every cache entry this run did not use (a revoked permission, a
// story no longer published). Call it once the export is complete.
func (p *Preparer) Finish() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if entries, err := os.ReadDir(p.opts.OutDir); err == nil {
		for _, e := range entries {
			name := e.Name()
			if (variantFileRe.MatchString(name) && !p.written[name]) || (len(name) > 9 && name[:9] == ".variant-") {
				_ = os.Remove(filepath.Join(p.opts.OutDir, name))
			}
		}
	}
	p.cache.prune(p.used)
}

// ReadVariants implements domain.ImageVariantStore (issue #457 / SNAP-08):
// the JSON snapshot writer bundles the prepared variant bytes into the
// immutable artifact, reading them from the media cache that prepared them.
func (p *Preparer) ReadVariants(paths []string) (map[string][]byte, error) {
	return p.cache.ReadVariants(paths)
}

// Report implements domain.ImagePreparer.
func (p *Preparer) Report() domain.MediaReport {
	p.mu.Lock()
	defer p.mu.Unlock()
	r := p.report
	if r.Omitted != nil {
		r.Omitted = make(map[string]int, len(p.report.Omitted))
		for k, v := range p.report.Omitted {
			r.Omitted[k] = v
		}
	}
	return r
}
