package stagedcopy

import (
	"hosaka.cc/virga/seam"
)

// IsUser reports whether v implements [seam.User].
func IsUser(v any) bool {
	_, ok := v.(seam.User)

	return ok
}
