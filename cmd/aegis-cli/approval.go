package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"

	"github.com/aegis/aegis/internal/capability"
)

func gatewayURL() string {
	if u := os.Getenv("AEGIS_GATEWAY_URL"); u != "" {
		return u
	}
	return "http://localhost:8443"
}

func authToken() string {
	return os.Getenv("AEGIS_OIDC_TOKEN")
}

func doRequest(method, path string, body io.Reader, out any) error {
	req, err := http.NewRequest(method, gatewayURL()+path, body)
	if err != nil {
		return err
	}
	tok := authToken()
	if tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("status %d", resp.StatusCode)
	}
	if out == nil {
		return nil
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

func approvalListCmd(args []string) {
	fs := flag.NewFlagSet("list", flag.ExitOnError)
	ws := fs.String("workspace", "", "workspace id (optional)")
	state := fs.String("state", "", "filter by state (optional)")
	_ = fs.Parse(args)
	path := "/api/v1/approvals"
	if *ws != "" {
		path += "?workspace_id=" + *ws
	}
	if *state != "" {
		sep := "?"
		if *ws != "" {
			sep = "&"
		}
		path += sep + "state=" + *state
	}
	var out struct {
		Items []capability.Approval `json:"items"`
	}
	if err := doRequest("GET", path, nil, &out); err != nil {
		fmt.Fprintf(os.Stderr, "list: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("%d approvals\n", len(out.Items))
	for _, a := range out.Items {
		fmt.Printf("  %s  %-9s  %-12s  %s\n", a.ID, a.State, a.RiskClass, a.Action)
	}
}

func approvalShowCmd(args []string) {
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, "show: missing approval id")
		os.Exit(2)
	}
	var out capability.Approval
	if err := doRequest("GET", "/api/v1/approvals/"+args[0], nil, &out); err != nil {
		fmt.Fprintf(os.Stderr, "show: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(out)
}

func approvalDecideCmd(args []string, approve bool) {
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, "decide: missing approval id")
		os.Exit(2)
	}
	fs := flag.NewFlagSet("decide", flag.ExitOnError)
	reason := fs.String("reason", "manual decision", "decision reason")
	_ = fs.Parse(args[1:])
	decision := "deny"
	if approve {
		decision = "approve"
	}
	body, err := json.Marshal(map[string]string{
		"decision": decision,
		"reason":   *reason,
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "decide: %v\n", err)
		os.Exit(1)
	}
	path := "/api/v1/approvals/" + args[0] + "/decision"
	var out capability.Approval
	if err := doRequest("POST", path, bytes.NewReader(body), &out); err != nil {
		fmt.Fprintf(os.Stderr, "decide: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("approval %s now %s\n", out.ID, out.State)
}
