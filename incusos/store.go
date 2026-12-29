package incusos

import (
	"hosaka.cc/virga/internal/release"
	public "hosaka.cc/virga/release"
)

// fullStore is the store s with the methods that only Virga's own packages call.
func fullStore(s *public.Store) *release.Store {
	return (*release.Store)(s)
}

// verifyIndex fails unless upstream signed the index.
func verifyIndex(signed []byte) error {
	_, err := release.ParseVerifiedIndex(signed, indexRoot())

	return err
}
