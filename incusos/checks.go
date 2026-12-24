package incusos

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"hosaka.cc/virga/model"
)

// The issues a virtual node's security state reports, SPEC 7.2: it has no physical TPM and the engine enables its agent.
var virtualIssues = []string{"using swtpm", "incus-agent is/was fully enabled"}

// Ready holds when every node was read and reports system_is_ready.
var Ready model.Check = func(c *model.Cluster) error {
	return eachNode(c, ready)
}

// NodeReady holds when node was read and reports system_is_ready.
func NodeReady(node string) model.Check {
	return func(c *model.Cluster) error {
		s := From(c)

		n, ok := s.Nodes[node]
		if !ok {
			return fmt.Errorf("%s isn't in the model", node)
		}

		return ready(s, node, n)
	}
}

// Diagnosable holds when every node's fallback listener has a fixed port and trusts the certificate the observation used.
var Diagnosable model.Check = func(c *model.Cluster) error {
	return eachNode(c, diagnosable)
}

// Trusted holds when every node's security state is what its kind of cluster should report: trusted on a real one, degraded by its swtpm and agent alone on a virtual one.
var Trusted model.Check = func(c *model.Cluster) error {
	return eachNode(c, trusted)
}

// eachNode joins what check says of each node on one line, by name. One that answered on a certificate of its own fails whatever it said.
func eachNode(c *model.Cluster, check func(s *State, name string, n Node) error) error {
	s := From(c)

	var errs []error

	for _, name := range slices.Sorted(maps.Keys(s.Nodes)) {
		if s.Nodes[name].Unread == "" && c.Nodes[name].OwnCertificate != "" {
			errs = append(errs, fmt.Errorf("%s isn't a member, and nothing has verified the certificate it answers with", name))

			continue
		}

		errs = append(errs, check(s, name, s.Nodes[name]))
	}

	return join(errs...)
}

func unanswered(name string, n Node) error {
	return fmt.Errorf("%s doesn't answer: %s", name, n.Unread)
}

func ready(_ *State, name string, n Node) error {
	if n.Unread != "" {
		return unanswered(name, n)
	}

	if !n.Ready {
		return fmt.Errorf("%s isn't ready yet", name)
	}

	return nil
}

func diagnosable(s *State, name string, n Node) error {
	if n.Unread != "" {
		return unanswered(name, n)
	}

	if n.Fallback.Address == "" {
		return fmt.Errorf("%s's fallback listener is on a random port", name)
	}

	if !slices.Contains(n.Fallback.Trusted, s.Client) {
		return fmt.Errorf("%s's fallback listener doesn't trust the certificate Virga uses", name)
	}

	return nil
}

func trusted(s *State, name string, n Node) error {
	if n.Unread != "" {
		return unanswered(name, n)
	}

	if n.Security.Trusted {
		return nil
	}

	if n.Security.Status == "" {
		return fmt.Errorf("%s's security state is degraded, and its status doesn't say why", name)
	}

	issues := strings.Split(n.Security.Status, ", ")
	if s.Virtual {
		issues = slices.DeleteFunc(issues, func(issue string) bool { return slices.Contains(virtualIssues, issue) })
	}

	if len(issues) == 0 {
		return nil
	}

	return fmt.Errorf("%s's security state is degraded: %s", name, strings.Join(issues, ", "))
}
