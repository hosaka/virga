package pick_test

import (
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/lxc/incus-os/incus-osd/api/images"

	"hosaka.cc/virga/internal/fake"
	"hosaka.cc/virga/release"
	"hosaka.cc/virga/test/pick"
)

func on(version string, channels ...string) images.UpdateFull {
	u := images.UpdateFull{}
	u.Format = "1.0"
	u.Version = version
	u.Channels = channels

	return u
}

// upstream lists two daily builds over three stable releases, the second of them the one the tests pass over.
func upstream() []images.UpdateFull {
	return []images.UpdateFull{
		on("202612212004", "daily"),
		on("202612202004", "daily"),
		on("202612192303", "testing", "stable"),
		on("202612182214", "testing", "stable"),
		on("202612151427", "testing", "stable"),
	}
}

// served is an empty store whose upstream lists updates, and the count of the requests upstream got.
func served(t *testing.T, updates ...images.UpdateFull) (*release.Store, *atomic.Int32) {
	t.Helper()

	signed := fake.SignedIndex(t, images.Index{Format: "1.0", Updates: updates})
	requests := &atomic.Int32{}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)

		if r.URL.Path != "/index.sjson" {
			http.NotFound(w, r)

			return
		}

		_, _ = w.Write(signed)
	}))
	t.Cleanup(server.Close)

	return &release.Store{Dir: t.TempDir(), Upstream: server.URL}, requests
}

// requireRun is For's answer, which has to be expected.
func requireRun(t *testing.T, s *release.Store, want string, expected pick.Run) pick.Run {
	t.Helper()

	got, err := pick.For(t.Context(), s, want)
	if err != nil || got != expected {
		t.Fatalf("For(%q) on channel %q = %+v, %v, want %+v", want, s.Channel, got, err, expected)
	}

	return got
}

func TestForOnStable(t *testing.T) {
	s, _ := served(t, upstream()...)

	requireRun(t, s, "", pick.Run{Channel: "stable", Release: "202612192303", Older: "202612151427"})
}

func TestForOnDaily(t *testing.T) {
	s, _ := served(t, upstream()...)
	s.Channel = "daily"

	requireRun(t, s, "", pick.Run{Channel: "daily", Release: "202612212004", Older: "202612192303"})
}

func TestForWhenTheNewestStableIsNewerThanTheNewestDaily(t *testing.T) {
	s, _ := served(t, on("600", "stable"), on("500", "daily"), on("200", "stable"))
	s.Channel = "daily"

	requireRun(t, s, "", pick.Run{Channel: "daily", Release: "500", Older: "200"})
}

func TestForPassesOverAnUnbootedNewest(t *testing.T) {
	s, _ := served(t, upstream()[3:]...)

	requireRun(t, s, "", pick.Run{Channel: "stable", Release: "202612151427"})
}

func TestForANamedDailyBuild(t *testing.T) {
	s, _ := served(t, upstream()...)

	requireRun(t, s, "202612202004", pick.Run{Channel: "daily", Release: "202612202004", Older: "202612192303"})

	entries, err := os.ReadDir(s.Dir)
	if err != nil || len(entries) != 0 {
		t.Fatalf("after For the store holds %v, %v, want nothing, For only says what a run takes", entries, err)
	}
}

func TestForOfAReleaseWithNoneOlder(t *testing.T) {
	s, _ := served(t, upstream()...)

	_, _, err := requireRun(t, s, "202612151427", pick.Run{Channel: "stable", Release: "202612151427"}).Pair()

	const want = "release 202612151427 has no stable release older than it, upstream or in the store, so a test that needs two releases can't run"
	if err == nil || err.Error() != want {
		t.Fatalf("Pair() = %v, want %q", err, want)
	}
}

func TestPair(t *testing.T) {
	older, newer, err := pick.Run{Channel: "daily", Release: "500", Older: "200"}.Pair()
	if err != nil || older != "200" || newer != "500" {
		t.Fatalf("Pair() = %q, %q, %v, want 200 and 500", older, newer, err)
	}
}

func TestForOfAStoredReleaseWhenUpstreamCantBeRead(t *testing.T) {
	s, _ := served(t, upstream()...)

	_, err := s.Ensure(t.Context(), "202612192303")
	if err != nil {
		t.Fatalf("Ensure: %v", err)
	}

	s.Upstream += "/missing"

	got, err := pick.For(t.Context(), s, "202612192303")
	if err != nil || got.Channel != "stable" || got.Release != "202612192303" || got.Older != "" {
		t.Fatalf("For(202612192303) with no upstream to read = %+v, %v, want the stored release on stable with none older", got, err)
	}

	_, _, err = got.Pair()
	if err == nil || !strings.Contains(err.Error(), "upstream's index failed") || strings.Contains(err.Error(), "upstream or in the store") {
		t.Fatalf("Pair() = %v, want upstream's failure, which leaves unknown whether upstream has an older release", err)
	}
}

func TestForRefusesWhatIsNoVersion(t *testing.T) {
	s, requests := served(t, upstream()...)

	_, err := pick.For(t.Context(), s, "x; rm -rf ~")
	if err == nil || !strings.Contains(err.Error(), "isn't a release version") {
		t.Fatalf("For(%q) = %v, want the store's refusal of what isn't a version", "x; rm -rf ~", err)
	}

	entries, err := os.ReadDir(s.Dir)
	if err != nil || len(entries) != 0 || requests.Load() != 0 {
		t.Fatalf("after the refusal the store holds %v, %v, and upstream got %d requests, want nothing and none", entries, err, requests.Load())
	}
}

func TestForOfAChannelUpstreamLacks(t *testing.T) {
	s, _ := served(t, upstream()...)
	s.Channel = "dayli"

	_, err := pick.For(t.Context(), s, "")
	if err == nil || !strings.Contains(err.Error(), "dayli") || !strings.Contains(err.Error(), "daily, stable, testing") {
		t.Fatalf("For(\"\") on channel dayli = %v, want an error naming dayli and the channels daily, stable, testing", err)
	}
}

func TestPrune(t *testing.T) {
	stored := func(channel string, versions ...string) []release.Stored {
		var list []release.Stored

		for _, v := range versions {
			list = append(list, release.Stored{Version: v, Channels: []string{channel}})
		}

		return list
	}

	for _, c := range []struct {
		name   string
		stored []release.Stored
		run    pick.Run
		want   []string
	}{
		{
			name:   "a daily run keeps its older release and the stable one before it",
			stored: slices.Concat(stored("daily", "30", "20", "10"), stored("stable", "15", "05")),
			run:    pick.Run{Channel: "daily", Release: "30", Older: "15"},
			want:   []string{"10", "20"},
		},
		{
			name:   "a daily run deletes the stable releases older than the one before its older release",
			stored: slices.Concat(stored("daily", "30"), stored("stable", "15", "12", "08", "05")),
			run:    pick.Run{Channel: "daily", Release: "30", Older: "15"},
			want:   []string{"05", "08"},
		},
		{
			name:   "a stable release newer than a daily run's older one stays",
			stored: slices.Concat(stored("daily", "30"), stored("stable", "40", "15", "12", "08")),
			run:    pick.Run{Channel: "daily", Release: "30", Older: "15"},
			want:   []string{"08"},
		},
		{
			name:   "a daily run with no older release deletes no stable release",
			stored: slices.Concat(stored("daily", "30", "20"), stored("stable", "15", "05")),
			run:    pick.Run{Channel: "daily", Release: "30"},
			want:   []string{"20"},
		},
		{
			name: "a testing run keeps its older release and the one before it",
			stored: []release.Stored{
				{Version: "25", Channels: []string{"testing", "stable"}},
				{Version: "15", Channels: []string{"testing", "stable"}},
				{Version: "12", Channels: []string{"testing"}},
				{Version: "10", Channels: []string{"testing", "stable"}},
				{Version: "05", Channels: []string{"testing", "stable"}},
			},
			run:  pick.Run{Channel: "testing", Release: "25", Older: "15"},
			want: []string{"05", "12"},
		},
		{
			name:   "a stable run keeps its older release",
			stored: stored("stable", "25", "15", "05"),
			run:    pick.Run{Channel: "stable", Release: "25", Older: "15"},
			want:   []string{"05"},
		},
		{
			name:   "a stable run with none older keeps its release alone",
			stored: stored("stable", "25", "15", "05"),
			run:    pick.Run{Channel: "stable", Release: "25"},
			want:   []string{"05", "15"},
		},
		{
			name:   "a directory with no index stays",
			stored: append(stored("daily", "30", "20"), release.Stored{Version: "10"}),
			run:    pick.Run{Channel: "daily", Release: "30", Older: "15"},
			want:   []string{"20"},
		},
		{
			name: "the older release stays when it is on the run's channel too",
			stored: []release.Stored{
				{Version: "30", Channels: []string{"daily"}},
				{Version: "15", Channels: []string{"daily", "stable"}},
				{Version: "10", Channels: []string{"daily"}},
			},
			run:  pick.Run{Channel: "daily", Release: "30", Older: "15"},
			want: []string{"10"},
		},
	} {
		got := pick.Prune(c.stored, c.run)
		if !slices.Equal(got, c.want) {
			t.Errorf("%s: Prune = %v, want %v", c.name, got, c.want)
		}
	}
}
