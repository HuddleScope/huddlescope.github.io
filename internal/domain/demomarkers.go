package domain

// DemoMarkers mirrors the demo-marker grep in
// .github/workflows/publish-site.yml; a guard test in internal/cli pins the
// workflow list against this constant so the two cannot drift. The list is a
// content policy: v1 snapshot artifacts fail validation when a document
// carries one of these markers (issue #459 / SNAP-10, mirroring the legacy
// archive gate), and the rendered-site gate refuses to publish HTML that
// leaks one.
var DemoMarkers = []string{
	"example.com",
	"seed-run-",
	"top-free-agents-2024",
	"pro-bowl-2025-format",
	"preseason-week-1-overview",
}
