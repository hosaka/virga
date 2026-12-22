package cli

import (
	"hosaka.cc/virga/runtime"
)

// SnapshotTable is env snapshot list's header and rows of states, in the columns letters picks, every one for "".
func SnapshotTable(states []runtime.LayerState, letters string) ([]string, [][]string, error) {
	columns := newColumns(layerColumns...)

	if letters != "" {
		err := columns.Set(letters)
		if err != nil {
			return nil, nil, err
		}
	}

	header, rows := columns.table(states)

	return header, rows, nil
}

// WaitForChildren waits until every process --detach started has ended.
func WaitForChildren() {
	children.Wait()
}
