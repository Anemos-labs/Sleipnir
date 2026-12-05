package agent

import (
	"testing"

	"github.com/anemos-labs/sleipnir/internal/provider"
)

// Only an error that blames the images turns them off: a bad request that names them, or a server error whose own message says
// images were the problem. An outage page that mentions an image in passing does not.
func TestImageRefusalNeedsTheErrorToBlameImages(t *testing.T) {
	cases := []struct {
		pe   *provider.Error
		want bool
	}{
		{&provider.Error{Kind: provider.ErrBadRequest, Message: "image_url is not supported for this model"}, true},
		{&provider.Error{Kind: provider.ErrServer, Message: "upstream: image input not supported"}, true},
		{&provider.Error{Kind: provider.ErrServer, Message: "failed to process image"}, true},
		{stallError(), true},
		{&provider.Error{Kind: provider.ErrServer, Message: "The provider returned an error", Raw: []byte(`<html><img src="logo.png" alt="image"></html>`)}, false},
		{&provider.Error{Kind: provider.ErrServer, Message: "bad gateway"}, false},
		{&provider.Error{Kind: provider.ErrUnknown, Message: "connection reset"}, false},
		{&provider.Error{Kind: provider.ErrContextLength, Message: "image too large for context"}, false},
	}
	for _, c := range cases {
		if got := imageRefusal(c.pe); got != c.want {
			t.Errorf("%v %q: refusal %v, want %v", c.pe.Kind, c.pe.Message, got, c.want)
		}
	}
}
