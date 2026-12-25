package substrate

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/lxc/incus/v7/shared/api"

	"hosaka.cc/virga/internal/fake"
)

// wrote are the variables of the names, each given as its GUID and name.
func wrote(names ...[2]string) variables {
	vars := variables{}

	for _, n := range names {
		if vars[n[0]] == nil {
			vars[n[0]] = map[string]*api.InstanceNVRAMVariable{}
		}

		vars[n[0]][n[1]] = &api.InstanceNVRAMVariable{}
	}

	return vars
}

var (
	customMode = [2]string{"c076ec0c-7028-4399-a072-71ee5c448b9f", "CustomMode"}
	bootOrder  = [2]string{"8be4df61-93ca-11d2-aa0d-00e098032b8c", "BootOrder"}
	early      = [2]string{"eb704011-1402-11d3-8e77-00a0c969723b", "MTC"} // written before either
)

func TestSettingOf(t *testing.T) {
	for name, tt := range map[string]struct {
		vars              variables
		secureBoot, known bool
	}{
		"nothing yet":                   {wrote(), false, false},
		"nothing that tells":            {wrote(early), false, false},
		"Secure Boot, still booting":    {wrote(early, customMode), false, true},
		"Secure Boot, booted":           {wrote(early, customMode, bootOrder), false, true},
		"booted without Secure Boot":    {wrote(early, bootOrder), true, true},
		"the name under another vendor": {wrote([2]string{early[0], "BootOrder"}), false, false},
	} {
		secureBoot, known := settingOf(tt.vars)
		if secureBoot != tt.secureBoot || known != tt.known {
			t.Errorf("%s: settingOf = %v, %v, want %v, %v", name, secureBoot, known, tt.secureBoot, tt.known)
		}
	}
}

// awaitSoon has awaitSetting read every millisecond, for deadline at most.
func awaitSoon(t *testing.T, deadline time.Duration) {
	t.Helper()

	poll, before := firmwarePoll, firmwareDeadline
	firmwarePoll, firmwareDeadline = time.Millisecond, deadline

	t.Cleanup(func() { firmwarePoll, firmwareDeadline = poll, before })
}

func TestAwaitSettingReadsAgain(t *testing.T) {
	awaitSoon(t, time.Minute)

	reads := 0

	secureBoot, err := awaitSetting(t.Context(), func() (variables, error) {
		reads++

		switch reads {
		case 1, 2:
			return nil, errors.New("Unexpected data")
		case 3:
			return wrote(), nil
		default:
			return wrote(bootOrder), nil
		}
	})
	if err != nil || !secureBoot || reads != 4 {
		t.Fatalf("awaitSetting = %v, %v after %d reads, want true after 4", secureBoot, err, reads)
	}
}

func TestAwaitSettingGivesUp(t *testing.T) {
	awaitSoon(t, 20*time.Millisecond)

	_, err := awaitSetting(t.Context(), func() (variables, error) { return nil, errors.New("Unexpected data") })
	if err == nil {
		t.Fatal("awaitSetting succeeded, want its deadline")
	}

	if !strings.Contains(err.Error(), "Unexpected data") {
		t.Errorf("awaitSetting = %v, want what the last read said", err)
	}
}

func TestAwaitSettingIsInterrupted(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())

	_, err := awaitSetting(ctx, func() (variables, error) {
		cancel()

		return wrote(), nil
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("awaitSetting = %v, want context.Canceled", err)
	}
}

func TestSecureBootWithoutTheExtension(t *testing.T) {
	node := fake.NewNode(t)

	secureBoot, err := hostOf(t, node).SecureBoot(t.Context(), DefaultPool)
	if err != nil || secureBoot {
		t.Fatalf("SecureBoot = %v, %v, want false", secureBoot, err)
	}

	if slices.ContainsFunc(node.Requests(), func(r string) bool { return !strings.HasPrefix(r, "GET ") }) {
		t.Fatalf("the host was asked for %v, want nothing created", node.Requests())
	}
}

func TestSecureBootFailureSaysHowToGoOn(t *testing.T) {
	node := fake.NewNode(t)
	node.AsRemote(t, "projects", "instance_nvram")
	node.HandleFunc("/1.0/projects", func(*http.Request) (int, any) { return http.StatusBadRequest, "no projects today" })

	h, err := Connect()
	if err != nil {
		t.Fatalf("Connect: %v", err)
	}

	_, err = h.SecureBoot(t.Context(), DefaultPool)
	if err == nil {
		t.Fatal("SecureBoot succeeded, want the host's refusal")
	}

	for _, want := range []string{"Secure Boot", "no projects today", "VIRGA_SECUREBOOT=true", "--secureboot=false"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("SecureBoot = %v, want %q in it", err, want)
		}
	}
}
