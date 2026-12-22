package install

import (
	"testing"

	"github.com/lxc/incus-os/incus-osd/api/images"

	"hosaka.cc/virga/release"
)

func TestCheckNewest(t *testing.T) {
	entry := func(version string, channels ...string) images.UpdateFull {
		u := images.UpdateFull{}
		u.Version = version
		u.Channels = channels

		return u
	}

	idx := &release.Index{Index: images.Index{Updates: []images.UpdateFull{
		entry("300", "daily"),
		entry("200", "testing", "stable"),
		entry("100", "testing", "stable"),
	}}}

	err := checkNewest(idx, "200")
	if err != nil {
		t.Fatalf("checkNewest(200) = %v", err)
	}

	err = checkNewest(idx, "100")
	if err == nil || err.Error() != "release 100 isn't the newest stable release in its stored index, 200 is, so no node would take it" {
		t.Fatalf("checkNewest(100) = %v", err)
	}

	err = checkNewest(&release.Index{Index: images.Index{Updates: []images.UpdateFull{entry("300", "daily")}}}, "300")
	if err == nil || err.Error() != "release 300 isn't on stable in its stored index, which has no stable release, so no node would take it" {
		t.Fatalf("checkNewest(300) with no stable release = %v", err)
	}
}
