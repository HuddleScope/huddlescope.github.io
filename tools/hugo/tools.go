//go:build tools

// Package hugo pins the Hugo static site generator used to build the site
// (issue #289). The blank import makes Hugo a direct requirement of this
// module so Dependabot (gomod, directory /tools/hugo) proposes its updates;
// the `tool` directive in go.mod lets scripts/hugo.sh run it with
// `go tool -modfile=tools/hugo/go.mod hugo`. The build tag keeps the file out
// of every build.
package hugo

import _ "github.com/gohugoio/hugo"
