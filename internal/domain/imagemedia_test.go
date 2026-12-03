package domain

import (
	"strings"
	"testing"
)

// Prepared images and delivery modes (issue #322).

func allowedPolicy() ImagePolicy {
	return ImagePolicy{
		Status:       ImagePolicyAllowed,
		Evidence:     "https://publisher.test/terms",
		Attribution:  "Photo: Publisher",
		AllowedHosts: []string{"img.publisher.test"},
	}
}

func TestImagePolicy_DeliveryValidation(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*ImagePolicy)
		errSub string
	}{
		{"default none", func(p *ImagePolicy) {}, ""},
		{"remote", func(p *ImagePolicy) { p.Delivery = ImageDeliveryRemote }, ""},
		{"copy with resize", func(p *ImagePolicy) {
			p.Delivery = ImageDeliveryCopy
			p.Transformations = []string{ImageTransformResize}
		}, ""},
		{"copy and cache", func(p *ImagePolicy) {
			p.Delivery = ImageDeliveryCopy
			p.Transformations = []string{ImageTransformResize, ImageTransformFormat}
			p.Cache = true
		}, ""},
		{"copy without resize", func(p *ImagePolicy) { p.Delivery = ImageDeliveryCopy }, "requires the resize"},
		{"cache without copy", func(p *ImagePolicy) { p.Delivery = ImageDeliveryRemote; p.Cache = true }, "cache requires delivery copy"},
		{"unknown delivery", func(p *ImagePolicy) { p.Delivery = "proxy" }, "must be none, remote or copy"},
		{"delivery on unknown status", func(p *ImagePolicy) {
			*p = ImagePolicy{Delivery: ImageDeliveryRemote}
		}, "requires status allowed"},
		{"delivery on denied status", func(p *ImagePolicy) {
			*p = ImagePolicy{Status: ImagePolicyDenied, Delivery: ImageDeliveryCopy, Transformations: []string{"resize"}}
		}, "requires status allowed"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := allowedPolicy()
			tc.mutate(&p)
			err := p.Validate()
			if tc.errSub == "" && err != nil {
				t.Fatalf("Validate() = %v", err)
			}
			if tc.errSub != "" && (err == nil || !strings.Contains(err.Error(), tc.errSub)) {
				t.Fatalf("Validate() = %v, want %q", err, tc.errSub)
			}
		})
	}
}

func TestImagePolicy_Deliverable(t *testing.T) {
	unknown := ImagePolicy{}
	none := allowedPolicy()
	remote := allowedPolicy()
	remote.Delivery = ImageDeliveryRemote
	cp := allowedPolicy()
	cp.Delivery = ImageDeliveryCopy
	// A delivery on a policy that is not allowed never delivers.
	denied := ImagePolicy{Status: ImagePolicyDenied, Delivery: ImageDeliveryRemote}
	for name, tc := range map[string]struct {
		p                ImagePolicy
		withCopy, noCopy bool
	}{
		"unknown": {unknown, false, false},
		"none":    {none, false, false},
		"denied":  {denied, false, false},
		"remote":  {remote, true, true},
		"copy":    {cp, true, false},
	} {
		if got := tc.p.Deliverable(true); got != tc.withCopy {
			t.Errorf("%s: Deliverable(true) = %v", name, got)
		}
		if got := tc.p.Deliverable(false); got != tc.noCopy {
			t.Errorf("%s: Deliverable(false) = %v", name, got)
		}
	}
}

func localImage() StoryImage {
	return StoryImage{
		URL: "https://img.publisher.test/a.jpg", Attribution: "Photo: Publisher",
		SourceID: "pub", SourceName: "Publisher", ArticleURL: "https://publisher.test/news/1",
		Provenance: ImageFromMediaContent, Delivery: StoryImageLocal,
		Variants: []ImageVariant{
			{Path: "media/0123456789abcdef0123456789abcdef.jpg", Width: 320, Height: 180, Bytes: 9000, MIMEType: "image/jpeg"},
			{Path: "media/abcdefabcdefabcdefabcdefabcdefab.png", Width: 640, Height: 360, Bytes: 90000, MIMEType: "image/png"},
		},
	}
}

func TestStoryImage_DeliveryValidation(t *testing.T) {
	if err := localImage().Validate(); err != nil {
		t.Fatalf("valid local image: %v", err)
	}
	cases := map[string]func(*StoryImage){
		"unknown delivery":      func(i *StoryImage) { i.Delivery = "proxy" },
		"local without variant": func(i *StoryImage) { i.Variants = nil },
		"remote with variants":  func(i *StoryImage) { i.Delivery = StoryImageRemote },
		"legacy with variants":  func(i *StoryImage) { i.Delivery = "" },
		"traversal path":        func(i *StoryImage) { i.Variants[0].Path = "media/../../etc/passwd.jpg" },
		"absolute URL path":     func(i *StoryImage) { i.Variants[0].Path = "https://evil.test/x.jpg" },
		"svg":                   func(i *StoryImage) { i.Variants[0].Path = "media/0123456789abcdef0123456789abcdef.svg" },
		"mime mismatch":         func(i *StoryImage) { i.Variants[0].MIMEType = "image/png" },
		"too small":             func(i *StoryImage) { i.Variants[0].Height = 10 },
		"unordered":             func(i *StoryImage) { i.Variants[1].Width = 300 },
		"duplicate":             func(i *StoryImage) { i.Variants[1].Path = i.Variants[0].Path },
		"oversized":             func(i *StoryImage) { i.Variants[1].Bytes = MaxVariantBytes + 1 },
		"empty":                 func(i *StoryImage) { i.Variants[1].Bytes = 0 },
		"too many": func(i *StoryImage) {
			for n := 0; n < MaxImageVariants; n++ {
				i.Variants = append(i.Variants, i.Variants[1])
			}
		},
	}
	for name, mutate := range cases {
		img := localImage()
		img.Variants = append([]ImageVariant(nil), img.Variants...)
		mutate(&img)
		if img.Validate() == nil {
			t.Errorf("%s: invalid image accepted", name)
		}
	}
	remote := localImage()
	remote.Delivery, remote.Variants = StoryImageRemote, nil
	if err := remote.Validate(); err != nil {
		t.Errorf("remote image: %v", err)
	}
}

func TestSnapshot_VariantPaths(t *testing.T) {
	img := localImage()
	s := Snapshot{Stories: []SnapshotStory{{ID: "a", Image: &img}, {ID: "b"}, {ID: "c", Image: &img}}}
	got := s.VariantPaths()
	if len(got) != 2 || got[0] != img.Variants[0].Path || got[1] != img.Variants[1].Path {
		t.Errorf("VariantPaths() = %v", got)
	}
}

func TestImageDeliveryViolations(t *testing.T) {
	local := localImage()
	remote := localImage()
	remote.Delivery, remote.Variants = StoryImageRemote, nil
	legacy := localImage()
	legacy.Delivery, legacy.Variants = "", nil
	snap := Snapshot{Stories: []SnapshotStory{{ID: "l", Image: &local}, {ID: "r", Image: &remote}, {ID: "old", Image: &legacy}, {ID: "none"}}}

	cp := allowedPolicy()
	cp.Delivery = ImageDeliveryCopy
	rm := allowedPolicy()
	rm.Delivery = ImageDeliveryRemote
	for name, tc := range map[string]struct {
		policy ImagePolicy
		ok     bool
		want   []string
	}{
		"copy permitted":   {cp, true, []string{"r"}},
		"remote permitted": {rm, true, []string{"l"}},
		"revoked":          {allowedPolicy(), true, []string{"l", "r"}},
		"source removed":   {ImagePolicy{}, false, []string{"l", "r"}},
	} {
		got := ImageDeliveryViolations(snap, func(string) (ImagePolicy, bool) { return tc.policy, tc.ok })
		var ids []string
		for _, v := range got {
			ids = append(ids, v.StoryID)
		}
		if strings.Join(ids, ",") != strings.Join(tc.want, ",") {
			t.Errorf("%s: violations = %v, want %v", name, ids, tc.want)
		}
	}
}

func TestMediaPolicy_Validate(t *testing.T) {
	if err := DefaultMediaPolicy().Validate(); err != nil {
		t.Fatalf("default policy: %v", err)
	}
	p := DefaultMediaPolicy()
	if p.TargetBytes(320) != 120<<10 || p.TargetBytes(640) != 120<<10 || p.TargetBytes(960) != 250<<10 {
		t.Errorf("targets = %d %d %d", p.TargetBytes(320), p.TargetBytes(640), p.TargetBytes(960))
	}
	cases := map[string]func(*MediaPolicy){
		"no widths":         func(p *MediaPolicy) { p.Widths = nil },
		"too many widths":   func(p *MediaPolicy) { p.Widths = []int{100, 200, 300, 400} },
		"unordered widths":  func(p *MediaPolicy) { p.Widths = []int{640, 320} },
		"bad quality":       func(p *MediaPolicy) { p.JPEGQualities = []int{100} },
		"no qualities":      func(p *MediaPolicy) { p.JPEGQualities = nil },
		"huge target":       func(p *MediaPolicy) { p.HeroMaxBytes = MaxVariantBytes + 1 },
		"zero budget":       func(p *MediaPolicy) { p.BudgetBytes = 0 },
		"zero concurrency":  func(p *MediaPolicy) { p.Concurrency = 0 },
		"total < timeout":   func(p *MediaPolicy) { p.TotalTimeout = p.Timeout / 2 },
		"too many redirect": func(p *MediaPolicy) { p.MaxRedirects = 10 },
		"negative cache":    func(p *MediaPolicy) { p.CacheMaxAge = -1 },
	}
	for name, mutate := range cases {
		p := DefaultMediaPolicy()
		mutate(&p)
		if p.Validate() == nil {
			t.Errorf("%s: invalid policy accepted", name)
		}
	}
}
