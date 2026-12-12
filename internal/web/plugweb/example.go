package plugweb

import (
	"embed"
	"io/fs"
)

//go:embed example/talking-avatar
var exampleFS embed.FS

// Example is the talking avatar of docs/examples/plugins/talking-avatar (a copy the tests keep equal to it): the files of a plugin
// whose web part is a face in the avatar slot that speaks while the assistant writes. The web fixture's agent writes it out.
func Example() fs.FS {
	sub, err := fs.Sub(exampleFS, "example/talking-avatar")
	if err != nil {
		panic(err) // the directory is part of the build
	}
	return sub
}
