package ovn_test

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"hosaka.cc/virga/ovn"
)

// recorded is what OVN printed, by the file's name in testdata.
func recorded(t *testing.T, file string) string {
	t.Helper()

	content, err := os.ReadFile(filepath.Join("testdata", file))
	if err != nil {
		t.Fatal(err)
	}

	return string(content)
}

func TestConnectionAddresses(t *testing.T) {
	for connection, want := range map[string][]string{
		"tcp:10.0.0.1:6641,tcp:10.0.0.2:6641":   {"10.0.0.1", "10.0.0.2"},
		"tcp:10.0.0.2:6641, tcp:10.0.0.1:6641,": {"10.0.0.2", "10.0.0.1"},
		"ssl:[fd00::1]:6641":                    {"fd00::1"},
		"tcp:central.lan:6641":                  {"central.lan"},
	} {
		got, err := ovn.Addresses(connection)
		if err != nil || !slices.Equal(got, want) {
			t.Errorf("addresses(%q) = %q, %v, want %q", connection, got, err, want)
		}
	}

	for connection, quoted := range map[string]string{
		"10.0.0.1":                         `"10.0.0.1"`,
		"tcp:10.0.0.1:6641,10.0.0.2:6641":  `"10.0.0.2:6641"`,
		"unix:/run/ovn/ovnnb_db.sock":      `"unix:/run/ovn/ovnnb_db.sock"`,
		"tcp:10.0.0.1":                     `"tcp:10.0.0.1"`,
		"tcp::6641":                        `"tcp::6641"`,
		"tcp:10.0.0.1:6641,tcp:fd00::1:66": `"tcp:fd00::1:66"`,
		" , ":                              "names no central",
	} {
		got, err := ovn.Addresses(connection)
		if err == nil || !strings.Contains(err.Error(), "network.ovn.northbound_connection") || !strings.Contains(err.Error(), quoted) {
			t.Errorf("addresses(%q) = %q, %v, want an error that has the key and %s", connection, got, err, quoted)
		}
	}
}

func TestParseStatus(t *testing.T) {
	northbound := []string{"tcp:10.171.3.101:6643", "tcp:10.171.3.102:6643", "tcp:10.171.3.103:6643"}
	southbound := []string{"tcp:10.171.3.101:6644", "tcp:10.171.3.102:6644", "tcp:10.171.3.103:6644"}

	for _, tc := range []struct {
		name   string
		output string
		want   ovn.Raft
	}{
		{"a leader", recorded(t, "leader-nb.txt"), ovn.Raft{Status: "cluster member", Leader: "self", Servers: northbound}},
		{"a follower", recorded(t, "follower-sb.txt"), ovn.Raft{Status: "cluster member", Leader: "e305", Servers: southbound}},
		{"without a majority", recorded(t, "without-majority-sb.txt"), ovn.Raft{Status: "disconnected from the cluster (election timeout)", Leader: "unknown", Servers: southbound}},
		{"on IPv6", "Status: cluster member\nLeader: self\nServers:\n    f28f (f28f at tcp:[fd00::1]:6644) (self)\n", ovn.Raft{Status: "cluster member", Leader: "self", Servers: []string{"tcp:[fd00::1]:6644"}}},
		{"no status", "\n\"cluster/status\" is not a valid command\nmore\n", ovn.Raft{Unread: `no status in the answer: "cluster/status" is not a valid command`}},
		{"nothing", "\n", ovn.Raft{Unread: "no status in the answer"}},
	} {
		got := ovn.ParseStatus(tc.output)
		if !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: parseStatus() = %+v, want %+v", tc.name, got, tc.want)
		}
	}
}

func TestTheHelpNamesWhatAnObservationRuns(t *testing.T) {
	for _, command := range ovn.Commands() {
		if !strings.Contains(ovn.Module{}.Executes(), command) {
			t.Errorf("the help says that the module %q, want %s in it", ovn.Module{}.Executes(), command)
		}
	}
}
