package definition

import (
	"fmt"
	"strings"
)

// ContractField is one named, typed input or output of a workflow node.
type ContractField struct {
	Name     string
	Type     string
	Required bool
}

// ContractNode is one workflow stage with its declared input and output contract.
type ContractNode struct {
	ID      string
	Inputs  []ContractField
	Outputs []ContractField
}

// ContractEdge is one directed transition between two workflow nodes.
type ContractEdge struct{ From, To string }

// ContractIssue is one contract violation found in a workflow.
type ContractIssue struct{ Node, Field, Code, Message string }

// ContractError collects contract violations in deterministic order.
type ContractError struct{ Issues []ContractIssue }

func (e *ContractError) Error() string {
	msgs := make([]string, len(e.Issues))
	for i, is := range e.Issues {
		msgs[i] = is.Message
	}
	return strings.Join(msgs, "; ")
}

// NormalizeContractType lower-cases a declared contract type name; "" and "any" accept every value.
func NormalizeContractType(name string) string {
	return strings.ToLower(strings.TrimSpace(name))
}

// ValidateWorkflowContracts checks a workflow DAG with distinct node ids and edges between
// declared nodes before its blueprint is saved: each required input of a node must be output by
// an upstream node, with a compatible type, on every path that reaches the node. Issue codes
// are input_missing, input_not_on_all_paths and type_mismatch, in node and field order.
func ValidateWorkflowContracts(nodes []ContractNode, edges []ContractEdge) error {
	var issues []ContractIssue
	index := make(map[string]int, len(nodes))
	outType := make([]map[string]string, len(nodes))
	for i, n := range nodes {
		index[n.ID] = i
		outType[i] = make(map[string]string, len(n.Outputs))
		for _, f := range n.Outputs {
			outType[i][f.Name] = f.Type
		}
	}
	preds := make([][]int, len(nodes))
	for _, e := range edges {
		from, okFrom := index[e.From]
		to, okTo := index[e.To]
		if okFrom && okTo {
			preds[to] = append(preds[to], from)
		}
	}
	for i, n := range nodes {
		anc := ancestors(i, preds)
		for _, in := range n.Inputs {
			var producers []int
			for _, a := range anc {
				if _, ok := outType[a][in.Name]; ok {
					producers = append(producers, a)
				}
			}
			if len(producers) == 0 {
				if in.Required {
					issues = append(issues, ContractIssue{n.ID, in.Name, "input_missing", fmt.Sprintf("node %q input %q: no upstream node outputs it", n.ID, in.Name)})
				}
				continue
			}
			if in.Required && !availableBefore(preds, outType, in.Name)[i] {
				issues = append(issues, ContractIssue{n.ID, in.Name, "input_not_on_all_paths", fmt.Sprintf("node %q input %q: a path reaches it without an upstream output", n.ID, in.Name)})
			}
			want := NormalizeContractType(in.Type)
			for _, p := range producers {
				got := NormalizeContractType(outType[p][in.Name])
				if want != "" && want != "any" && got != "" && got != "any" && want != got {
					issues = append(issues, ContractIssue{n.ID, in.Name, "type_mismatch", fmt.Sprintf("node %q input %q expects %s, upstream node %q outputs %s", n.ID, in.Name, want, nodes[p].ID, got)})
				}
			}
		}
	}
	if len(issues) == 0 {
		return nil
	}
	return &ContractError{issues}
}

// ancestors returns every node that can reach i, in deterministic order.
func ancestors(i int, preds [][]int) []int {
	seen, out, queue := map[int]bool{i: true}, []int{}, append([]int(nil), preds[i]...)
	for len(queue) > 0 {
		n := queue[0]
		queue = queue[1:]
		if !seen[n] {
			seen[n] = true
			out = append(out, n)
			queue = append(queue, preds[n]...)
		}
	}
	return out
}

// availableBefore reports, per node, whether key is output by an upstream node on every path
// that reaches it. Nothing is available before a node without predecessors: that is where paths start.
func availableBefore(preds [][]int, outType []map[string]string, key string) []bool {
	avail := make([]bool, len(preds))
	for changed := true; changed; {
		changed = false
		for i, ps := range preds {
			if avail[i] || len(ps) == 0 {
				continue
			}
			avail[i] = true
			for _, p := range ps {
				_, produced := outType[p][key]
				avail[i] = avail[i] && (produced || avail[p])
			}
			changed = changed || avail[i]
		}
	}
	return avail
}

// RowDecodeError is one row a LIST query could not decode; Index is its position in the raw result.
type RowDecodeError struct {
	Index int
	Err   error
}

func (e RowDecodeError) Error() string { return fmt.Sprintf("row %d: %v", e.Index, e.Err) }

// DecodeRowsSafe decodes every row and keeps going when one fails, so a single corrupt or
// legacy-schema row is reported in badRows instead of failing the whole list.
func DecodeRowsSafe[T any](rawRows [][]byte, decode func([]byte) (T, error)) (decoded []T, badRows []RowDecodeError) {
	for i, raw := range rawRows {
		v, err := decode(raw)
		if err != nil {
			badRows = append(badRows, RowDecodeError{i, err})
			continue
		}
		decoded = append(decoded, v)
	}
	return decoded, badRows
}
