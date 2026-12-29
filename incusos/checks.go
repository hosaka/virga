package incusos

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"hosaka.cc/virga/model"
)

// The issues a virtual node's security state reports: it has no physical TPM and the engine enables its agent.
var virtualIssues = []string{"using swtpm", "incus-agent is/was fully enabled"}

// Ready is the check incusos.ready. It passes when every node answered on its
// IncusOS API and reports that the system is ready. It doesn't look at the
// status of the members in the Incus cluster.
//
// The error names each node that fails, in the order of the names. As
// [Diagnosable] and [Trusted] do, Ready also fails for a node that answered
// with a certificate of its own, because nothing verified that certificate. A
// node that is not a member of a real cluster answers so. Ready panics when the
// model has no part of this module.
var Ready model.Check = checkReady

func checkReady(c *model.Cluster) error {
	return eachNode(c, ready)
}

// NodeReady returns the check that passes when node answered on its IncusOS API
// and reports that the system is ready. It is [Ready] for one node, for a gate
// or a wait on that node.
//
// The check fails when the part of this module has no node of that name. It
// panics when the model has no part of this module.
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

// Diagnosable is the check incusos.diagnosable. It passes when the fallback
// listener of every node has a fixed port and trusts the client certificate
// that the observation used. The fallback listener is the second way into the
// IncusOS API, which IncusOS opens when Incus fails to start.
//
// Without both, Virga can't read the logs of a node whose Incus failed. The
// check says nothing about whether a node has a problem now. It fails for a
// node that didn't answer.
var Diagnosable model.Check = checkDiagnosable

func checkDiagnosable(c *model.Cluster) error {
	return eachNode(c, diagnosable)
}

// Trusted is the check incusos.trusted. On a real cluster it passes when
// IncusOS on every node reports its security state as trusted. If a node
// reports the state as degraded, the check fails with the reasons that IncusOS
// gives.
//
// The virtual machines of an environment report the state as degraded, because
// they have a TPM in software and run the Incus agent. On an environment the
// check accepts these two reasons and no other. It fails for a node that didn't
// answer.
var Trusted model.Check = checkTrusted

func checkTrusted(c *model.Cluster) error {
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

	if !slices.Contains(n.Fallback.Trusted, s.ClientFingerprint) {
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
