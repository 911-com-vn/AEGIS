package definition

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"testing"
)

func TestValidateWorkflowContracts(t *testing.T) {
	f := func(name, typ string, required bool) ContractField { return ContractField{name, typ, required} }
	n := func(id string, ins, outs []ContractField) ContractNode { return ContractNode{id, ins, outs} }
	e := func(from, to string) ContractEdge { return ContractEdge{from, to} }
	plan := n("plan", nil, []ContractField{f("plan", "string", false), f("score", "number", false)})
	build := n("build", []ContractField{f("plan", "ANY", true), f("score", "number", false), f("ticket", "string", false)},
		[]ContractField{f("diff", "object", false)})
	check := func(name string, want []string, nodes []ContractNode, edges []ContractEdge) {
		t.Run(name, func(t *testing.T) {
			var got []string
			if err := ValidateWorkflowContracts(nodes, edges); err != nil {
				var ce *ContractError
				if !errors.As(err, &ce) {
					t.Fatalf("error is not *ContractError: %v", err)
				}
				for _, is := range ce.Issues {
					got = append(got, is.Code)
				}
			}
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("codes = %v, want %v", got, want)
			}
		})
	}
	check("compatible chain", nil, []ContractNode{plan, build, n("ship", []ContractField{f("diff", "object", true), f("ticket", "string", false)}, nil)},
		[]ContractEdge{e("plan", "build"), e("build", "ship")})
	check("key on one branch only", []string{"input_not_on_all_paths"},
		[]ContractNode{plan, build, n("lint", []ContractField{f("plan", "string", true)}, nil), n("ship", []ContractField{f("diff", "object", true)}, nil)},
		[]ContractEdge{e("plan", "build"), e("plan", "lint"), e("build", "ship"), e("lint", "ship")})
	check("required key nobody outputs", []string{"input_missing"},
		[]ContractNode{plan, n("build", []ContractField{f("ticket", "string", true)}, nil)}, []ContractEdge{e("plan", "build")})
	check("producer that is not upstream", []string{"input_missing"}, []ContractNode{n("build", []ContractField{f("plan", "string", true)}, nil), plan}, nil)
	check("primitive type mismatch", []string{"type_mismatch"},
		[]ContractNode{plan, n("build", []ContractField{f("score", "string", true)}, nil)}, []ContractEdge{e("plan", "build")})
	check("branches disagree on type", []string{"type_mismatch"},
		[]ContractNode{plan, n("a", nil, []ContractField{f("r", "object", false)}), n("b", nil, []ContractField{f("r", "string", false)}),
			n("merge", []ContractField{f("r", "object", true)}, nil)}, []ContractEdge{e("plan", "a"), e("plan", "b"), e("a", "merge"), e("b", "merge")})
	check("optional input of wrong upstream type", []string{"type_mismatch"}, []ContractNode{plan, n("build", []ContractField{f("score", "object", false)}, nil)}, []ContractEdge{e("plan", "build")})
	check("cycle and unknown edge stay conservative", []string{"input_not_on_all_paths"},
		[]ContractNode{plan, n("a", nil, nil), n("b", []ContractField{f("plan", "string", true)}, nil)},
		[]ContractEdge{e("plan", "a"), e("a", "b"), e("b", "a"), e("ghost", "a")})
	err := ValidateWorkflowContracts([]ContractNode{plan, n("build", []ContractField{f("score", "string", true)}, nil)}, []ContractEdge{e("plan", "build")})
	if fmt.Sprint(err) != `node "build" input "score" expects string, upstream node "plan" outputs number` {
		t.Fatalf("error does not name node, field and both types: %v", err)
	}
}

func TestDecodeRowsSafe(t *testing.T) {
	decode := func(raw []byte) (int, error) {
		var v int
		return v, json.Unmarshal(raw, &v)
	}
	decoded, bad := DecodeRowsSafe([][]byte{[]byte("1"), []byte("{"), []byte("2")}, decode)
	if !reflect.DeepEqual(decoded, []int{1, 2}) || len(bad) != 1 || bad[0].Index != 1 || bad[0].Err == nil || bad[0].Error() == "" {
		t.Fatalf("decoded = %v, bad = %+v", decoded, bad)
	}
	if decoded, bad = DecodeRowsSafe([][]byte{[]byte("7")}, decode); !reflect.DeepEqual(decoded, []int{7}) || bad != nil {
		t.Fatalf("all-good rows: decoded = %v, bad = %+v", decoded, bad)
	}
	if decoded, bad = DecodeRowsSafe(nil, decode); decoded != nil || bad != nil {
		t.Fatalf("no rows: decoded = %v, bad = %+v", decoded, bad)
	}
}
