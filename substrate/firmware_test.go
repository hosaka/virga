package substrate

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"sync"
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

// checkSoon has the check read every millisecond, for limit at most.
func checkSoon(t *testing.T, limit time.Duration) {
	t.Helper()

	poll, before := firmwarePoll, firmwareLimit
	firmwarePoll, firmwareLimit = time.Millisecond, limit

	t.Cleanup(func() { firmwarePoll, firmwareLimit = poll, before })
}

// firmwareHost is a connected host whose generic firmware has Secure Boot, and its projects' descriptions by name. The operation hangs, one of create, start and delete, never ends.
func firmwareHost(t *testing.T, hangs string) (*Host, *sync.Map) {
	t.Helper()

	node, projects := fake.NewNode(t), &sync.Map{}
	node.AsRemote(t, "projects", "instances", "storage", "network", "instance_nvram")
	node.HandleFunc("/1.0/events", func(*http.Request) (int, any) { return http.StatusForbidden, "no events" })

	for _, none := range []string{"storage-pools", "networks", "profiles"} {
		node.Handle("/1.0/"+none, []string{})
	}

	operation := func(id string) (int, any) {
		node.HandleFunc("/1.0/operations/"+id+"/wait", func(r *http.Request) (int, any) {
			if id == hangs {
				<-r.Context().Done()
			}

			return http.StatusOK, api.Operation{ID: id, StatusCode: api.Success}
		})

		return http.StatusAccepted, api.Operation{ID: id, StatusCode: api.Running}
	}

	node.HandleFunc("/1.0/projects", func(r *http.Request) (int, any) {
		if r.Method == http.MethodGet {
			return http.StatusOK, []api.Project{}
		}

		var created api.ProjectsPost

		_ = json.NewDecoder(r.Body).Decode(&created)
		projects.Store(created.Name, created.Description)

		node.HandleFunc("/1.0/projects/"+created.Name, func(r *http.Request) (int, any) {
			if r.Method == http.MethodDelete {
				projects.Delete(created.Name)
			}

			return http.StatusOK, api.Project{Name: created.Name, ProjectPut: created.ProjectPut}
		})

		return http.StatusOK, nil
	})

	node.HandleFunc("/1.0/instances", func(r *http.Request) (int, any) {
		if r.Method == http.MethodGet {
			return http.StatusOK, []string{"/1.0/instances/firmware"}
		}

		return operation("create")
	})
	node.HandleFunc("/1.0/instances/firmware", func(*http.Request) (int, any) { return operation("delete") })
	node.HandleFunc("/1.0/instances/firmware/state", func(r *http.Request) (int, any) {
		if r.Method == http.MethodGet {
			return http.StatusOK, api.InstanceState{StatusCode: api.Stopped}
		}

		return operation("start")
	})
	node.Handle("/1.0/instances/firmware/nvram", wrote(customMode))

	h, err := Connect()
	if err != nil {
		t.Fatalf("Connect: %v", err)
	}

	return h, projects
}

// notes are the lines the host notes from now on.
func notes(t *testing.T, h *Host) *[]string {
	t.Helper()

	var lines []string

	err := h.SetTrace(Trace{Note: func(noted ...string) { lines = append(lines, noted...) }})
	if err != nil {
		t.Fatalf("SetTrace: %v", err)
	}

	return &lines
}

func TestSecureBootNotesWhatItFound(t *testing.T) {
	checkSoon(t, time.Minute)

	h, projects := firmwareHost(t, "")
	noted := notes(t, h)

	secureBoot, err := h.SecureBoot(t.Context(), DefaultPool)
	if err != nil || secureBoot {
		t.Fatalf("SecureBoot = %v, %v, want false", secureBoot, err)
	}

	want := []string{"found security.secureboot=false from the host's firmware"}
	if !slices.Equal(*noted, want) {
		t.Errorf("SecureBoot noted %q, want %q", *noted, want)
	}

	projects.Range(func(name, _ any) bool {
		t.Errorf("SecureBoot left project %s", name)

		return true
	})
}

func TestSecureBootTakesNoLongerThanItsLimit(t *testing.T) {
	for hangs, want := range map[string]string{
		"create": "creating machine firmware",
		"start":  "machine firmware",
		"delete": "incus project delete --force virga:vg-firmware-",
	} {
		t.Run(hangs, func(t *testing.T) {
			checkSoon(t, 2*time.Second)

			h, projects := firmwareHost(t, hangs)

			_, err := h.SecureBoot(t.Context(), DefaultPool)
			if err == nil {
				t.Fatalf("SecureBoot succeeded, want its limit")
			}

			for _, part := range []string{"it took longer than 2s", want, "VIRGA_SECUREBOOT=true"} {
				if !strings.Contains(err.Error(), part) {
					t.Errorf("SecureBoot = %v, want %q in it", err, part)
				}
			}

			projects.Range(func(name, description any) bool {
				if hangs != "delete" {
					t.Errorf("SecureBoot left project %s", name)
				}

				if description != "A Virga check of the host's firmware for Secure Boot" {
					t.Errorf("project %s is described as %q, want what it is for", name, description)
				}

				return true
			})
		})
	}
}

func TestAwaitSettingReadsAgain(t *testing.T) {
	checkSoon(t, time.Minute)

	reads := 0

	secureBoot, err := awaitSetting(t.Context(), time.Now().Add(time.Minute), func() (variables, error) {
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

func TestAwaitSettingGivesUpWithWhatItReadLast(t *testing.T) {
	checkSoon(t, 20*time.Millisecond)

	const failed, silent = "Unexpected data", "it wrote neither CustomMode nor BootOrder"

	for name, tt := range map[string]struct {
		fails func(read int) bool
		want  string
	}{
		"reads that all fail":        {func(int) bool { return true }, failed},
		"a first read that fails":    {func(read int) bool { return read == 1 }, silent},
		"reads that fail in the end": {func(read int) bool { return read > 1 }, failed},
	} {
		reads := 0

		_, err := awaitSetting(t.Context(), time.Now().Add(20*time.Millisecond), func() (variables, error) {
			reads++

			if tt.fails(reads) {
				return nil, errors.New(failed)
			}

			return wrote(early), nil
		})
		if err == nil || !strings.HasSuffix(err.Error(), tt.want) || reads < 2 {
			t.Errorf("%s: awaitSetting = %v after %d reads, want it to end in %q", name, err, reads, tt.want)
		}
	}
}

func TestAwaitSettingIsInterrupted(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())

	_, err := awaitSetting(ctx, time.Now().Add(time.Minute), func() (variables, error) {
		cancel()

		return wrote(), nil
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("awaitSetting = %v, want context.Canceled", err)
	}
}

func TestSecureBootWithoutTheExtension(t *testing.T) {
	node := fake.NewNode(t)
	h := hostOf(t, node)
	noted := notes(t, h)

	secureBoot, err := h.SecureBoot(t.Context(), DefaultPool)
	if err != nil || secureBoot {
		t.Fatalf("SecureBoot = %v, %v, want false", secureBoot, err)
	}

	if len(*noted) != 1 || !strings.Contains((*noted)[0], "can't tell") || strings.Contains((*noted)[0], "found") {
		t.Errorf("SecureBoot noted %q, want one line saying that this Incus can't tell", *noted)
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
