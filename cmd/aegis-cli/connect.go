package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

const (
	connectExitOK      = 0
	connectExitFailure = 1
	connectExitPartial = 3
)

type connectClientResult struct {
	Client     string `json:"client"`
	ConfigPath string `json:"config_path"`
	Status     string `json:"status"` // connected | unchanged | rotated | disconnected | not_configured | failed
	AccountID  string `json:"account_id,omitempty"`
	ToolsCount int    `json:"tools_count,omitempty"`
	Error      string `json:"error,omitempty"`
}

type connectOptions struct {
	GatewayURL  string
	AdminToken  string
	WorkspaceID string
	ServerName  string
	Clients     []string
	ExpiresDays int
	Rotate      bool
	DryRun      bool
	AsJSON      bool
	HomeDir     string
	AppDataDir  string
	OSName      string
	HTTPClient  *http.Client
}

func runConnect(args []string) {
	fs := flag.NewFlagSet("connect", flag.ExitOnError)
	gatewayURL := fs.String("gateway", envOrDefault("AEGIS_GATEWAY_URL", "http://127.0.0.1:8443"), "AEGIS gateway base URL")
	workspace := fs.String("workspace", os.Getenv("AEGIS_WORKSPACE_ID"), "Workspace ID for minted service account")
	serverName := fs.String("name", "aegis", "MCP server entry name in client config")
	clientsRaw := fs.String("clients", "claude-code,claude-desktop,codex,cursor", "Comma-separated clients")
	expiresRaw := fs.String("expires", "90d", "Service account token lifetime (e.g. 90d)")
	rotate := fs.Bool("rotate", false, "Mint a fresh token even if existing entry verifies")
	dryRun := fs.Bool("dry-run", false, "Check config paths and gateway without writing files")
	asJSON := fs.Bool("json", false, "Emit machine-readable JSON summary")
	_ = fs.Parse(args)

	days, err := parseConnectExpiryDays(*expiresRaw)
	if err != nil {
		fmt.Fprintf(os.Stderr, "aegis connect: %v\n", err)
		os.Exit(2)
	}
	home, _ := os.UserHomeDir()
	opts := connectOptions{
		GatewayURL:  strings.TrimRight(strings.TrimSpace(*gatewayURL), "/"),
		AdminToken:  strings.TrimSpace(os.Getenv("AEGIS_OIDC_TOKEN")),
		WorkspaceID: strings.TrimSpace(*workspace),
		ServerName:  strings.TrimSpace(*serverName),
		Clients:     splitClients(*clientsRaw),
		ExpiresDays: days,
		Rotate:      *rotate,
		DryRun:      *dryRun,
		AsJSON:      *asJSON,
		HomeDir:     home,
		AppDataDir:  os.Getenv("APPDATA"),
		OSName:      runtime.GOOS,
		HTTPClient:  &http.Client{Timeout: 15 * time.Second},
	}
	results, code := executeConnect(opts)
	printConnectResults(results, opts.AsJSON)
	os.Exit(code)
}

func runDisconnect(args []string) {
	fs := flag.NewFlagSet("disconnect", flag.ExitOnError)
	serverName := fs.String("name", "aegis", "MCP server entry name to remove")
	clientsRaw := fs.String("clients", "claude-code,claude-desktop,codex,cursor", "Comma-separated clients")
	asJSON := fs.Bool("json", false, "Emit machine-readable JSON summary")
	_ = fs.Parse(args)

	home, _ := os.UserHomeDir()
	opts := connectOptions{
		ServerName: strings.TrimSpace(*serverName),
		Clients:    splitClients(*clientsRaw),
		AsJSON:     *asJSON,
		HomeDir:    home,
		AppDataDir: os.Getenv("APPDATA"),
		OSName:     runtime.GOOS,
	}
	results, code := executeDisconnect(opts)
	printConnectResults(results, opts.AsJSON)
	os.Exit(code)
}

func runConnectStatus(args []string) {
	fs := flag.NewFlagSet("status", flag.ExitOnError)
	gatewayURL := fs.String("gateway", envOrDefault("AEGIS_GATEWAY_URL", "http://127.0.0.1:8443"), "AEGIS gateway base URL")
	serverName := fs.String("name", "aegis", "MCP server entry name to inspect")
	clientsRaw := fs.String("clients", "claude-code,claude-desktop,codex,cursor", "Comma-separated clients")
	asJSON := fs.Bool("json", false, "Emit machine-readable JSON summary")
	_ = fs.Parse(args)

	home, _ := os.UserHomeDir()
	opts := connectOptions{
		GatewayURL: strings.TrimRight(strings.TrimSpace(*gatewayURL), "/"),
		ServerName: strings.TrimSpace(*serverName),
		Clients:    splitClients(*clientsRaw),
		AsJSON:     *asJSON,
		HomeDir:    home,
		AppDataDir: os.Getenv("APPDATA"),
		OSName:     runtime.GOOS,
		HTTPClient: &http.Client{Timeout: 10 * time.Second},
	}
	results, code := executeStatus(opts)
	printConnectResults(results, opts.AsJSON)
	os.Exit(code)
}

func envOrDefault(key, def string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return def
}

func splitClients(raw string) []string {
	var out []string
	seen := map[string]struct{}{}
	for _, part := range strings.Split(raw, ",") {
		c := strings.ToLower(strings.TrimSpace(part))
		if c == "" {
			continue
		}
		if _, dup := seen[c]; dup {
			continue
		}
		seen[c] = struct{}{}
		out = append(out, c)
	}
	return out
}

func parseConnectExpiryDays(raw string) (int, error) {
	s := strings.ToLower(strings.TrimSpace(raw))
	s = strings.TrimSuffix(s, "d")
	n, err := strconv.Atoi(s)
	if err != nil || n < 1 || n > 365 {
		return 0, fmt.Errorf("invalid --expires %q (use 1d..365d)", raw)
	}
	return n, nil
}

// clientConfigPath resolves each coding client's native MCP config path across
// Windows, macOS, and Linux (AG-24).
func clientConfigPath(client, osName, homeDir, appData string) (string, error) {
	switch client {
	case "claude-code":
		return filepath.Join(homeDir, ".claude.json"), nil
	case "claude-desktop":
		switch osName {
		case "windows":
			base := appData
			if base == "" {
				base = filepath.Join(homeDir, "AppData", "Roaming")
			}
			return filepath.Join(base, "Claude", "claude_desktop_config.json"), nil
		case "darwin":
			return filepath.Join(homeDir, "Library", "Application Support", "Claude", "claude_desktop_config.json"), nil
		default:
			return filepath.Join(homeDir, ".config", "Claude", "claude_desktop_config.json"), nil
		}
	case "codex":
		return filepath.Join(homeDir, ".codex", "config.toml"), nil
	case "cursor":
		return filepath.Join(homeDir, ".cursor", "mcp.json"), nil
	default:
		return "", fmt.Errorf("unsupported client %q", client)
	}
}

func executeConnect(opts connectOptions) ([]connectClientResult, int) {
	if opts.HTTPClient == nil {
		opts.HTTPClient = &http.Client{Timeout: 15 * time.Second}
	}
	if opts.ServerName == "" {
		opts.ServerName = "aegis"
	}
	mcpURL := opts.GatewayURL + "/mcp"
	results := make([]connectClientResult, 0, len(opts.Clients))

	for _, client := range opts.Clients {
		cfgPath, err := clientConfigPath(client, opts.OSName, opts.HomeDir, opts.AppDataDir)
		if err != nil {
			results = append(results, connectClientResult{Client: client, Status: "failed", Error: err.Error()})
			continue
		}
		res := connectClientResult{Client: client, ConfigPath: cfgPath}

		// 1. Read existing config safely: NEVER overwrite corrupt config!
		existingURL, existingToken, exists, err := readClientMCPEntry(client, cfgPath, opts.ServerName)
		if err != nil {
			res.Status = "failed"
			res.Error = fmt.Sprintf("refusing to overwrite corrupt config: %v", err)
			results = append(results, res)
			continue
		}

		// 2. Idempotency: if entry exists, points to same URL, and live tools/list succeeds (unless --rotate), keep untouched.
		if exists && !opts.Rotate && existingURL == mcpURL && existingToken != "" {
			if count, verr := verifyMCPToolsList(opts.HTTPClient, mcpURL, existingToken); verr == nil {
				res.Status = "unchanged"
				res.ToolsCount = count
				results = append(results, res)
				continue
			}
		}

		if opts.DryRun {
			res.Status = "dry_run"
			results = append(results, res)
			continue
		}

		// 3. Mint a dedicated 90-day service account + token for this client machine.
		accountID, token, err := mintClientServiceAccount(opts, client)
		if err != nil {
			res.Status = "failed"
			res.Error = err.Error()
			results = append(results, res)
			continue
		}
		res.AccountID = accountID

		// 4. Write entry preserving all other user settings/servers.
		if err := writeClientMCPEntry(client, cfgPath, opts.ServerName, mcpURL, token); err != nil {
			res.Status = "failed"
			res.Error = err.Error()
			results = append(results, res)
			continue
		}

		// 5. Read back from disk and verify with a real MCP tools/list round-trip!
		readURL, readToken, ok, err := readClientMCPEntry(client, cfgPath, opts.ServerName)
		if err != nil || !ok || readURL != mcpURL || readToken != token {
			res.Status = "failed"
			res.Error = "config verification failed after write"
			results = append(results, res)
			continue
		}
		count, err := verifyMCPToolsList(opts.HTTPClient, readURL, readToken)
		if err != nil {
			res.Status = "failed"
			res.Error = fmt.Sprintf("MCP tools/list verification failed: %v", err)
			results = append(results, res)
			continue
		}
		res.ToolsCount = count
		if exists && opts.Rotate {
			res.Status = "rotated"
		} else {
			res.Status = "connected"
		}
		results = append(results, res)
	}
	return results, connectExitCode(results)
}

func executeDisconnect(opts connectOptions) ([]connectClientResult, int) {
	if opts.ServerName == "" {
		opts.ServerName = "aegis"
	}
	results := make([]connectClientResult, 0, len(opts.Clients))
	for _, client := range opts.Clients {
		cfgPath, err := clientConfigPath(client, opts.OSName, opts.HomeDir, opts.AppDataDir)
		if err != nil {
			results = append(results, connectClientResult{Client: client, Status: "failed", Error: err.Error()})
			continue
		}
		res := connectClientResult{Client: client, ConfigPath: cfgPath}
		removed, err := removeClientMCPEntry(client, cfgPath, opts.ServerName)
		if err != nil {
			res.Status = "failed"
			res.Error = err.Error()
		} else if removed {
			res.Status = "disconnected"
		} else {
			res.Status = "not_configured"
		}
		results = append(results, res)
	}
	return results, connectExitCode(results)
}

func executeStatus(opts connectOptions) ([]connectClientResult, int) {
	if opts.HTTPClient == nil {
		opts.HTTPClient = &http.Client{Timeout: 10 * time.Second}
	}
	if opts.ServerName == "" {
		opts.ServerName = "aegis"
	}
	results := make([]connectClientResult, 0, len(opts.Clients))
	for _, client := range opts.Clients {
		cfgPath, err := clientConfigPath(client, opts.OSName, opts.HomeDir, opts.AppDataDir)
		if err != nil {
			results = append(results, connectClientResult{Client: client, Status: "failed", Error: err.Error()})
			continue
		}
		res := connectClientResult{Client: client, ConfigPath: cfgPath}
		mcpURL, token, exists, err := readClientMCPEntry(client, cfgPath, opts.ServerName)
		if err != nil {
			res.Status = "failed"
			res.Error = err.Error()
		} else if !exists {
			res.Status = "not_configured"
		} else if count, verr := verifyMCPToolsList(opts.HTTPClient, mcpURL, token); verr != nil {
			res.Status = "failed"
			res.Error = verr.Error()
		} else {
			res.Status = "connected"
			res.ToolsCount = count
		}
		results = append(results, res)
	}
	return results, connectExitCode(results)
}

func connectExitCode(results []connectClientResult) int {
	if len(results) == 0 {
		return connectExitFailure
	}
	okCount := 0
	for _, r := range results {
		if r.Status != "failed" {
			okCount++
		}
	}
	switch {
	case okCount == len(results):
		return connectExitOK
	case okCount == 0:
		return connectExitFailure
	default:
		return connectExitPartial
	}
}

func mintClientServiceAccount(opts connectOptions, client string) (accountID, secret string, err error) {
	host, _ := os.Hostname()
	if host == "" {
		host = "local"
	}
	name := fmt.Sprintf("cli-%s-%s-%d", sanitizeSAName(client), sanitizeSAName(host), time.Now().Unix()%100000)
	payload := map[string]any{
		"workspace_id": opts.WorkspaceID,
		"name":         name,
		"scopes":       []string{"factory.read", "work_item.read", "work_item.write", "run.read", "run.write", "data.read"},
		"token": map[string]any{
			"name":            client + "-mcp",
			"expires_in_days": opts.ExpiresDays,
		},
	}
	b, _ := json.Marshal(payload)
	req, err := http.NewRequest(http.MethodPost, opts.GatewayURL+"/api/v1/service-accounts", bytes.NewReader(b))
	if err != nil {
		return "", "", err
	}
	req.Header.Set("Content-Type", "application/json")
	if opts.AdminToken != "" {
		req.Header.Set("Authorization", "Bearer "+opts.AdminToken)
	}
	resp, err := opts.HTTPClient.Do(req)
	if err != nil {
		return "", "", fmt.Errorf("gateway request failed: %w", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != http.StatusCreated && resp.StatusCode != http.StatusOK {
		return "", "", fmt.Errorf("mint service account HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var out struct {
		Account struct {
			ID string `json:"id"`
		} `json:"account"`
		Token struct {
			Secret string `json:"token"`
		} `json:"token"`
	}
	if err := json.Unmarshal(body, &out); err != nil || out.Token.Secret == "" {
		return "", "", errors.New("gateway response missing minted service account token")
	}
	return out.Account.ID, out.Token.Secret, nil
}

func sanitizeSAName(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' {
			b.WriteRune(r)
		}
	}
	out := strings.Trim(b.String(), "-")
	if out == "" {
		return "host"
	}
	if len(out) > 20 {
		out = out[:20]
	}
	return out
}

func verifyMCPToolsList(client *http.Client, mcpURL, token string) (int, error) {
	reqBody := `{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{}}`
	req, err := http.NewRequest(http.MethodPost, mcpURL, strings.NewReader(reqBody))
	if err != nil {
		return 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if resp.StatusCode != http.StatusOK {
		return 0, fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	var rpc struct {
		Result struct {
			Tools []any `json:"tools"`
		} `json:"result"`
		Error *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(raw, &rpc); err != nil {
		return 0, fmt.Errorf("invalid JSON-RPC response: %w", err)
	}
	if rpc.Error != nil {
		return 0, errors.New(rpc.Error.Message)
	}
	return len(rpc.Result.Tools), nil
}

// --- JSON & Codex TOML config helpers (preserve user settings, fail-closed on corrupt files) ---

func readClientMCPEntry(client, cfgPath, serverName string) (mcpURL, token string, exists bool, err error) {
	raw, rerr := os.ReadFile(cfgPath)
	if errors.Is(rerr, os.ErrNotExist) {
		return "", "", false, nil
	}
	if rerr != nil {
		return "", "", false, rerr
	}
	if client == "codex" {
		return readCodexTOMLEntry(string(raw), serverName)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		return "", "", false, fmt.Errorf("malformed JSON in %s: %w", cfgPath, err)
	}
	servers, _ := doc["mcpServers"].(map[string]any)
	entry, ok := servers[serverName].(map[string]any)
	if !ok {
		return "", "", false, nil
	}
	u, _ := entry["url"].(string)
	headers, _ := entry["headers"].(map[string]any)
	authHdr, _ := headers["Authorization"].(string)
	tok := strings.TrimPrefix(authHdr, "Bearer ")
	return u, tok, true, nil
}

func writeClientMCPEntry(client, cfgPath, serverName, mcpURL, token string) error {
	if err := os.MkdirAll(filepath.Dir(cfgPath), 0o700); err != nil {
		return err
	}
	if client == "codex" {
		return writeCodexTOMLEntry(cfgPath, serverName, mcpURL, token)
	}
	doc := map[string]any{}
	if raw, err := os.ReadFile(cfgPath); err == nil {
		if err := json.Unmarshal(raw, &doc); err != nil {
			return fmt.Errorf("refusing to overwrite corrupt JSON in %s: %w", cfgPath, err)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	servers, ok := doc["mcpServers"].(map[string]any)
	if !ok || servers == nil {
		servers = map[string]any{}
	}
	servers[serverName] = map[string]any{
		"type": "http",
		"url":  mcpURL,
		"headers": map[string]any{
			"Authorization": "Bearer " + token,
		},
	}
	doc["mcpServers"] = servers
	formatted, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return err
	}
	formatted = append(formatted, '\n')
	return writeFileAtomic0600(cfgPath, formatted)
}

func removeClientMCPEntry(client, cfgPath, serverName string) (bool, error) {
	raw, err := os.ReadFile(cfgPath)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if client == "codex" {
		return removeCodexTOMLEntry(cfgPath, string(raw), serverName)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		return false, fmt.Errorf("refusing to edit corrupt JSON in %s: %w", cfgPath, err)
	}
	servers, ok := doc["mcpServers"].(map[string]any)
	if !ok {
		return false, nil
	}
	if _, exists := servers[serverName]; !exists {
		return false, nil
	}
	delete(servers, serverName)
	doc["mcpServers"] = servers
	formatted, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return false, err
	}
	formatted = append(formatted, '\n')
	return true, writeFileAtomic0600(cfgPath, formatted)
}

func readCodexTOMLEntry(content, serverName string) (mcpURL, token string, exists bool, err error) {
	header := fmt.Sprintf("[mcp_servers.%s]", serverName)
	hdrHeader := fmt.Sprintf("[mcp_servers.%s.http_headers]", serverName)
	inSection := ""
	for _, rawLine := range strings.Split(strings.ReplaceAll(content, "\r\n", "\n"), "\n") {
		line := strings.TrimSpace(rawLine)
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			inSection = line
			if inSection == header {
				exists = true
			}
			continue
		}
		if inSection == header && strings.HasPrefix(line, "url") {
			if _, val, ok := strings.Cut(line, "="); ok {
				mcpURL = strings.Trim(strings.TrimSpace(val), `"`)
			}
		}
		if inSection == hdrHeader && strings.HasPrefix(line, "Authorization") {
			if _, val, ok := strings.Cut(line, "="); ok {
				token = strings.TrimPrefix(strings.Trim(strings.TrimSpace(val), `"`), "Bearer ")
			}
		}
	}
	return mcpURL, token, exists, nil
}

func writeCodexTOMLEntry(cfgPath, serverName, mcpURL, token string) error {
	existing := ""
	if raw, err := os.ReadFile(cfgPath); err == nil {
		existing = string(raw)
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	cleaned := stripCodexTOMLSection(existing, serverName)
	block := fmt.Sprintf(
		"\n[mcp_servers.%s]\nurl = %q\n\n[mcp_servers.%s.http_headers]\nAuthorization = %q\n",
		serverName, mcpURL, serverName, "Bearer "+token,
	)
	final := strings.TrimRight(cleaned, "\n") + "\n" + strings.TrimLeft(block, "\n")
	return writeFileAtomic0600(cfgPath, []byte(final))
}

func removeCodexTOMLEntry(cfgPath, content, serverName string) (bool, error) {
	cleaned := stripCodexTOMLSection(content, serverName)
	if cleaned == content {
		return false, nil
	}
	return true, writeFileAtomic0600(cfgPath, []byte(cleaned))
}

func stripCodexTOMLSection(content, serverName string) string {
	header := fmt.Sprintf("[mcp_servers.%s]", serverName)
	hdrHeader := fmt.Sprintf("[mcp_servers.%s.http_headers]", serverName)
	lines := strings.Split(strings.ReplaceAll(content, "\r\n", "\n"), "\n")
	out := make([]string, 0, len(lines))
	skip := false
	for _, line := range lines {
		trim := strings.TrimSpace(line)
		if strings.HasPrefix(trim, "[") && strings.HasSuffix(trim, "]") {
			skip = (trim == header || trim == hdrHeader)
		}
		if !skip {
			out = append(out, line)
		}
	}
	return strings.Join(out, "\n")
}

func writeFileAtomic0600(path string, data []byte) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func printConnectResults(results []connectClientResult, asJSON bool) {
	if asJSON {
		b, _ := json.MarshalIndent(results, "", "  ")
		fmt.Println(string(b))
		return
	}
	for _, r := range results {
		if r.Error != "" {
			fmt.Printf("%-15s %-14s %s (%s)\n", r.Client, r.Status, r.ConfigPath, r.Error)
		} else {
			fmt.Printf("%-15s %-14s %s (tools=%d)\n", r.Client, r.Status, r.ConfigPath, r.ToolsCount)
		}
	}
}
