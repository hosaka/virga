package intake

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"go.yaml.in/yaml/v4"

	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/incusos"
	"hosaka.cc/virga/linstor"
	"hosaka.cc/virga/topology"
)

// The comments of the file.
const (
	createdByComment = `# created_by: code    # remove the first "#" if the code of this repository creates this pool`
	leftOutComment   = "# virga init left this secret out. Put the value in, or remove the field"
	newKeyComment    = leftOutComment + ". Without the field IncusOS makes a new key, which the peers don't know"
)

// YAML is the topology of r as a file that starts with comment, which has the # of each line and its newline. A field that was left out and a pool that the code can create have a comment of their own.
func YAML(r Result, comment string) ([]byte, error) {
	top, err := inOrder(r.Topology)
	if err != nil {
		return nil, err
	}

	var doc yaml.Node

	err = doc.Encode(top)
	if err != nil {
		return nil, err
	}

	remove(&doc, "virtual") // so that a copy gets the defaults

	for i, n := range r.Topology.Nodes {
		hardware := get(get(&doc, "nodes").Content[i], "hardware")

		for _, path := range incusos.LeftOutIn(n.Hardware) {
			field := leftOutAt(hardware, path)
			if field == nil {
				return nil, fmt.Errorf("node %s: the file has no field %s", n.Name, path)
			}

			field.LineComment = commentOn(path)
		}
	}

	modules := get(&doc, "modules")

	pools := get(get(modules, clusterModule), "pools")
	if pools != nil {
		for _, pool := range pools.Content {
			offerCreatedBy(pool)
		}
	}

	remote := get(modules, linstorModule)
	if remote != nil {
		offerCreatedBy(remote)
	}

	file, err := yaml.Marshal(&doc)
	if err != nil {
		return nil, err
	}

	// One column to the left, the key lines up with the others once its first # is gone.
	return []byte(comment + strings.ReplaceAll(string(file), " "+createdByComment, createdByComment)), nil
}

// inOrder is t whose sections have their keys in the order of the modules' types. Parse leaves a section as a map, which has them by name.
func inOrder(t *topology.Topology) (*topology.Topology, error) {
	ordered := *t
	ordered.Modules = maps.Clone(t.Modules)

	for module, section := range map[string]any{clusterModule: &cluster.Settings{}, linstorModule: &linstor.Settings{}} {
		found, err := t.Section(module, section)
		if err != nil {
			return nil, err
		}

		if found {
			ordered.Modules[module] = section
		}
	}

	return &ordered, nil
}

// commentOn is the comment on the field at path, which was left out.
func commentOn(path string) string {
	if strings.HasPrefix(path, "network.wireguard[") && strings.HasSuffix(path, ".private_key") {
		return newKeyComment
	}

	return leftOutComment
}

// offerCreatedBy puts the key created_by as a comment at the end of pool.
func offerCreatedBy(pool *yaml.Node) {
	pool.Content[len(pool.Content)-2].FootComment = createdByComment
}

// get is what the mapping n has under key, nil when it lacks key or is nil.
func get(n *yaml.Node, key string) *yaml.Node {
	if n == nil {
		return nil
	}

	for i := 0; i < len(n.Content); i += 2 {
		if n.Content[i].Value == key {
			return n.Content[i+1]
		}
	}

	return nil
}

// remove takes key out of the mapping n.
func remove(n *yaml.Node, key string) {
	for i := 0; i < len(n.Content); i += 2 {
		if n.Content[i].Value == key {
			n.Content = slices.Delete(n.Content, i, i+2)

			return
		}
	}
}

// leftOutAt is the field at path under n that was left out, nil when there is none. path is one of incusos.LeftOutIn, whose keys can have dots of their own, such as the name of a proxy server.
func leftOutAt(n *yaml.Node, path string) *yaml.Node {
	if n == nil {
		return nil
	}

	switch n.Kind {
	case yaml.ScalarNode:
		if path == "" && n.Value == incusos.LeftOut {
			return n
		}

	case yaml.SequenceNode:
		for i, element := range n.Content {
			rest, found := strings.CutPrefix(path, fmt.Sprintf("[%d]", i))
			if found {
				return leftOutAt(element, strings.TrimPrefix(rest, "."))
			}
		}

	case yaml.MappingNode:
		for i := 0; i < len(n.Content); i += 2 {
			rest, found := strings.CutPrefix(path, n.Content[i].Value)
			if !found {
				continue
			}

			field := leftOutAt(n.Content[i+1], strings.TrimPrefix(rest, "."))
			if field != nil {
				return field
			}
		}
	}

	return nil
}
