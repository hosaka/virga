package module

import (
	"slices"
	"sync/atomic"
)

// answered is the URL of the server that answered a target last, shared by every copy of the target.
type answered struct{ url atomic.Pointer[string] }

// note has url as the server that answered last. A nil a notes nothing.
func (a *answered) note(url string) {
	if a != nil {
		a.url.Store(&url)
	}
}

// first is urls in their order, with the noted URL moved to the front if it is among them. A nil a gives urls.
func (a *answered) first(urls []string) []string {
	if a == nil {
		return urls
	}

	noted := a.url.Load()
	if noted == nil {
		return urls
	}

	i := slices.Index(urls, *noted)
	if i < 0 {
		return urls
	}

	return slices.Concat(urls[i:i+1], urls[:i], urls[i+1:])
}
