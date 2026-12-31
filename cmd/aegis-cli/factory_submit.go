package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

const factorySubmitUsage = `usage: aegis factory submit [flags]

Submit a new Work Item to a factory via the AEGIS Gateway REST API without a browser.

Authentication order:
  1. --token flag or AEGIS_API_TOKEN environment variable
  2. OIDC client_credentials using AEGIS_OIDC_TOKEN_URL (or AEGIS_OIDC_ISSUER +
     /protocol/openid-connect/token), AEGIS_CLI_CLIENT_ID, and AEGIS_CLI_CLIENT_SECRET

flags:
  --gateway URL     Gateway base URL (default: $AEGIS_GATEWAY_URL or http://127.0.0.1:8443)
  --factory ID      Factory ID (required, or $AEGIS_FACTORY_ID)
  --title TEXT      Work item title (required)
  --body TEXT       Work item body / Order text
  --body-file PATH  Read work item body from a UTF-8 file
  --stage NAME      Optional start_stage (e.g. fix, security_scan, review)
  --budget USD      Optional budget_usd cap (e.g. 2.50)
  --max-tool-calls N Optional tool-call budget override (clamped by Gateway ceiling)
  --token TOKEN     Optional Bearer token (overrides OIDC client_credentials)
  --json            Print raw JSON response from Gateway
`

type factorySubmitConfig struct {
	gateway      string
	factory      string
	title        string
	body         string
	bodyFile     string
	stage        string
	budget       float64
	maxToolCalls int
	token        string
	jsonOut      bool
}

func factorySubmit(args []string, stdout, stderr io.Writer) int {
	cfg, err := parseFactorySubmitArgs(args, stderr)
	if errors.Is(err, errFactoryHelp) {
		fmt.Fprint(stdout, factorySubmitUsage)
		return 0
	}
	if err != nil {
		fmt.Fprintf(stderr, "aegis factory submit: %v\n", err)
		return 2
	}

	if cfg.bodyFile != "" {
		raw, rerr := os.ReadFile(cfg.bodyFile)
		if rerr != nil {
			fmt.Fprintf(stderr, "aegis factory submit: read --body-file: %v\n", rerr)
			return 1
		}
		cfg.body = string(raw)
	}

	client := &http.Client{Timeout: 30 * time.Second}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	bearer, err := resolveSubmitBearer(ctx, client, cfg.token)
	if err != nil {
		fmt.Fprintf(stderr, "aegis factory submit: auth: %v\n", err)
		return 1
	}

	payload := map[string]any{
		"title": cfg.title,
		"body":  cfg.body,
	}
	if cfg.stage != "" {
		payload["start_stage"] = cfg.stage
	}
	if cfg.budget > 0 {
		payload["budget_usd"] = cfg.budget
	}
	if cfg.maxToolCalls > 0 {
		payload["max_tool_calls"] = cfg.maxToolCalls
	}
	bodyBytes, err := json.Marshal(payload)
	if err != nil {
		fmt.Fprintf(stderr, "aegis factory submit: encode payload: %v\n", err)
		return 1
	}

	endpoint := strings.TrimRight(cfg.gateway, "/") + "/api/v1/factories/" + url.PathEscape(cfg.factory) + "/work-items"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(bodyBytes))
	if err != nil {
		fmt.Fprintf(stderr, "aegis factory submit: build request: %v\n", err)
		return 1
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+bearer)

	resp, err := client.Do(req)
	if err != nil {
		fmt.Fprintf(stderr, "aegis factory submit: request failed: %v\n", err)
		return 1
	}
	defer resp.Body.Close()
	respRaw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		fmt.Fprintf(stderr, "aegis factory submit: read response: %v\n", err)
		return 1
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		fmt.Fprintf(stderr, "aegis factory submit: HTTP %d: %s\n", resp.StatusCode, strings.TrimSpace(string(respRaw)))
		return 1
	}

	if cfg.jsonOut {
		fmt.Fprintln(stdout, strings.TrimSpace(string(respRaw)))
		return 0
	}
	var created struct {
		ID           string `json:"id"`
		State        string `json:"state"`
		CurrentStage string `json:"current_stage"`
		Title        string `json:"title"`
	}
	if err := json.Unmarshal(respRaw, &created); err != nil || created.ID == "" {
		fmt.Fprintln(stdout, strings.TrimSpace(string(respRaw)))
		return 0
	}
	fmt.Fprintf(stdout, "created work item %s (state=%s stage=%s) %s\n",
		created.ID, created.State, created.CurrentStage, created.Title)
	return 0
}

func parseFactorySubmitArgs(args []string, stderr io.Writer) (factorySubmitConfig, error) {
	var cfg factorySubmitConfig
	defGW := strings.TrimSpace(os.Getenv("AEGIS_GATEWAY_URL"))
	if defGW == "" {
		defGW = "http://127.0.0.1:8443"
	}
	fs := flag.NewFlagSet("aegis factory submit", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.StringVar(&cfg.gateway, "gateway", defGW, "Gateway base URL")
	fs.StringVar(&cfg.factory, "factory", strings.TrimSpace(os.Getenv("AEGIS_FACTORY_ID")), "Factory ID")
	fs.StringVar(&cfg.title, "title", "", "Work item title")
	fs.StringVar(&cfg.body, "body", "", "Work item body")
	fs.StringVar(&cfg.bodyFile, "body-file", "", "Path to work item body file")
	fs.StringVar(&cfg.stage, "stage", "", "Optional start_stage")
	fs.Float64Var(&cfg.budget, "budget", 0, "Optional budget_usd cap")
	fs.IntVar(&cfg.maxToolCalls, "max-tool-calls", 0, "Optional tool-call budget override")
	fs.StringVar(&cfg.token, "token", "", "Optional Bearer token")
	fs.BoolVar(&cfg.jsonOut, "json", false, "Emit raw JSON response")

	for _, a := range args {
		if a == "-h" || a == "--help" || a == "-help" {
			return cfg, errFactoryHelp
		}
	}
	if err := fs.Parse(args); err != nil {
		return cfg, err
	}
	cfg.gateway = strings.TrimSpace(cfg.gateway)
	cfg.factory = strings.TrimSpace(cfg.factory)
	cfg.title = strings.TrimSpace(cfg.title)
	cfg.stage = strings.TrimSpace(cfg.stage)
	cfg.token = strings.TrimSpace(cfg.token)
	if cfg.factory == "" {
		return cfg, errors.New("--factory (or AEGIS_FACTORY_ID) is required")
	}
	if cfg.title == "" {
		return cfg, errors.New("--title is required")
	}
	return cfg, nil
}

func resolveSubmitBearer(ctx context.Context, client *http.Client, flagToken string) (string, error) {
	if tok := strings.TrimSpace(flagToken); tok != "" {
		return tok, nil
	}
	if tok := strings.TrimSpace(os.Getenv("AEGIS_API_TOKEN")); tok != "" {
		return tok, nil
	}
	tokenURL := strings.TrimSpace(os.Getenv("AEGIS_OIDC_TOKEN_URL"))
	if tokenURL == "" {
		if iss := strings.TrimSpace(os.Getenv("AEGIS_OIDC_ISSUER")); iss != "" {
			tokenURL = strings.TrimRight(iss, "/") + "/protocol/openid-connect/token"
		}
	}
	clientID := strings.TrimSpace(os.Getenv("AEGIS_CLI_CLIENT_ID"))
	clientSecret := strings.TrimSpace(os.Getenv("AEGIS_CLI_CLIENT_SECRET"))
	if tokenURL == "" || clientID == "" || clientSecret == "" {
		return "", errors.New("set --token / AEGIS_API_TOKEN, or AEGIS_OIDC_TOKEN_URL + AEGIS_CLI_CLIENT_ID + AEGIS_CLI_CLIENT_SECRET")
	}

	form := url.Values{
		"grant_type":    {"client_credentials"},
		"client_id":     {clientID},
		"client_secret": {clientSecret},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, tokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return "", fmt.Errorf("build token request: %w", err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("token endpoint request: %w", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 256<<10))
	if err != nil {
		return "", fmt.Errorf("read token response: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("token endpoint HTTP %d", resp.StatusCode)
	}
	var out struct {
		AccessToken string `json:"access_token"`
	}
	if err := json.Unmarshal(raw, &out); err != nil || strings.TrimSpace(out.AccessToken) == "" {
		return "", errors.New("token endpoint returned empty access_token")
	}
	return out.AccessToken, nil
}
