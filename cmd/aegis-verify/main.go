package main

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

type verifyConfig struct {
	CPUs            int
	GoParallel      int
	GoTestTimeout   string
	VitestWorkers   int
	VitestTimeoutMS int
	CacheRoot       string
	VerifyFull      bool
}

func loadConfig() verifyConfig {
	cpus := DetectCPUs()
	goPar := envInt("AEGIS_GO_PARALLEL", cpus)
	vitestWorkers := envInt("AEGIS_VITEST_WORKERS", cpus)
	vitestTimeout := envInt("AEGIS_VITEST_TIMEOUT_MS", 15000)
	goTimeout := strings.TrimSpace(os.Getenv("AEGIS_GO_TEST_TIMEOUT"))
	if goTimeout == "" {
		goTimeout = "120s"
	}
	cacheRoot := strings.TrimSpace(os.Getenv("AEGIS_VERIFY_CACHE"))
	if cacheRoot == "" {
		cacheRoot = "/cache"
	}
	if st, err := os.Stat(cacheRoot); err != nil || !st.IsDir() || !isWritableDir(cacheRoot) {
		cacheRoot = filepath.Join(os.TempDir(), "aegis-verify-cache")
		_ = os.MkdirAll(cacheRoot, 0o755)
	}
	return verifyConfig{
		CPUs:            cpus,
		GoParallel:      goPar,
		GoTestTimeout:   goTimeout,
		VitestWorkers:   vitestWorkers,
		VitestTimeoutMS: vitestTimeout,
		CacheRoot:       cacheRoot,
		VerifyFull:      os.Getenv("AEGIS_VERIFY_FULL") == "1",
	}
}

func envInt(key string, fallback int) int {
	if raw := strings.TrimSpace(os.Getenv(key)); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n >= 1 {
			return n
		}
	}
	return fallback
}

func isWritableDir(dir string) bool {
	f, err := os.CreateTemp(dir, ".aegis-w-*")
	if err != nil {
		return false
	}
	name := f.Name()
	_ = f.Close()
	_ = os.Remove(name)
	return true
}

func setupEnv() {
	if runtime.GOOS == "windows" {
		if st, err := os.Stat(`C:\go\bin`); err == nil && st.IsDir() {
			p := os.Getenv("PATH")
			if !strings.Contains(strings.ToLower(p), `c:\go\bin`) {
				_ = os.Setenv("PATH", `C:\go\bin;`+p)
			}
		}
	}
	if st, err := os.Stat("/usr/local/go/bin"); err == nil && st.IsDir() {
		p := os.Getenv("PATH")
		if !strings.HasPrefix(p, "/usr/local/go/bin:") {
			_ = os.Setenv("PATH", "/usr/local/go/bin:"+p)
		}
	}
	if os.Getenv("MSYSTEM") != "" && os.Getenv("MSYS_NO_PATHCONV") == "" {
		_ = os.Setenv("MSYS_NO_PATHCONV", "1")
	}
}

func ensureNodeDeps(subdir string) error {
	target := filepath.Join(subdir, "node_modules")
	if _, err := os.Lstat(target); err == nil {
		return nil
	}
	src := filepath.Join("/opt/aegis-dev", subdir, "node_modules")
	entries, err := os.ReadDir(src)
	if err != nil {
		return nil // host dev checkout already manages node_modules
	}
	if err := os.MkdirAll(target, 0o755); err != nil {
		return err
	}
	for _, e := range entries {
		_ = os.Symlink(filepath.Join(src, e.Name()), filepath.Join(target, e.Name()))
	}
	return nil
}

type taskSpec struct {
	Name string
	Run  func() ([]byte, error)
}

func runParallel(tasks []taskSpec) int {
	type result struct {
		name string
		out  []byte
		err  error
		dur  time.Duration
	}
	results := make([]result, len(tasks))
	var wg sync.WaitGroup
	for i, t := range tasks {
		wg.Add(1)
		go func(idx int, ts taskSpec) {
			defer wg.Done()
			start := time.Now()
			out, err := ts.Run()
			results[idx] = result{name: ts.Name, out: out, err: err, dur: time.Since(start)}
		}(i, t)
	}
	wg.Wait()

	code := 0
	for _, r := range results {
		if r.err != nil {
			code = 1
			fmt.Fprintf(os.Stderr, "=== FAILED: %s (%.2fs) ===\n", r.name, r.dur.Seconds())
		} else {
			fmt.Printf("=== PASSED: %s (%.2fs) ===\n", r.name, r.dur.Seconds())
		}
		if len(r.out) > 0 {
			_, _ = os.Stdout.Write(r.out)
			if r.out[len(r.out)-1] != '\n' {
				fmt.Println()
			}
		}
	}
	return code
}

func execCmd(dir string, unsetEnv []string, name string, args ...string) ([]byte, error) {
	cmd := exec.Command(name, args...)
	if dir != "" {
		cmd.Dir = dir
	}
	if len(unsetEnv) > 0 {
		drop := map[string]struct{}{}
		for _, k := range unsetEnv {
			drop[k] = struct{}{}
		}
		env := make([]string, 0, len(os.Environ()))
		for _, kv := range os.Environ() {
			k, _, _ := strings.Cut(kv, "=")
			if _, skip := drop[k]; !skip {
				env = append(env, kv)
			}
		}
		cmd.Env = env
	}
	var buf bytes.Buffer
	cmd.Stdout = &buf
	cmd.Stderr = &buf
	err := cmd.Run()
	return buf.Bytes(), err
}

func goEnvDrop(cfg verifyConfig) []string {
	if cfg.VerifyFull {
		return nil
	}
	return []string{"AEGIS_TEST_PG", "AEGIS_PG_DSN"}
}

func runGoAll(cfg verifyConfig) int {
	p := strconv.Itoa(cfg.GoParallel)
	return runParallel([]taskSpec{
		{Name: "go build", Run: func() ([]byte, error) { return execCmd("", nil, "go", "build", "-p", p, "./...") }},
		{Name: "go vet", Run: func() ([]byte, error) { return execCmd("", nil, "go", "vet", "-p", p, "./...") }},
		{Name: "go test", Run: func() ([]byte, error) {
			return execCmd("", goEnvDrop(cfg), "go", "test", "-vet=off", "-timeout", cfg.GoTestTimeout, "-p", p, "./...")
		}},
	})
}

func runGoFast(cfg verifyConfig, dirs []string) ([]byte, error) {
	pkgs := expandAffectedGoPackages(dirs, "")
	if len(pkgs) == 1 && pkgs[0] == "./..." {
		code := runGoAll(cfg)
		if code != 0 {
			return nil, fmt.Errorf("go checks failed")
		}
		return nil, nil
	}
	p := strconv.Itoa(cfg.GoParallel)
	args := append([]string{"test", "-vet=off", "-timeout", cfg.GoTestTimeout, "-p", p}, pkgs...)
	return execCmd("", goEnvDrop(cfg), "go", args...)
}

func runNodeTests(cfg verifyConfig, files []string) ([]byte, error) {
	if err := ensureNodeDeps("node-daemon"); err != nil {
		return nil, err
	}
	if len(files) == 0 {
		globbed, err := filepath.Glob("node-daemon/test-fixtures/*_test.mjs")
		if err != nil {
			return nil, err
		}
		files = globbed
	}
	args := []string{"--test", fmt.Sprintf("--test-concurrency=%d", cfg.CPUs), "--test-timeout=30000"}
	args = append(args, files...)
	return execCmd("", nil, "node", args...)
}

func vitestBin() string {
	if runtime.GOOS == "windows" {
		return filepath.Join("node_modules", ".bin", "vitest.cmd")
	}
	return filepath.Join("node_modules", ".bin", "vitest")
}

func tscBin() string {
	if runtime.GOOS == "windows" {
		return filepath.Join("node_modules", ".bin", "tsc.cmd")
	}
	return filepath.Join("node_modules", ".bin", "tsc")
}

func runConsoleAll(cfg verifyConfig) int {
	_ = ensureNodeDeps("admin-console")
	tsInfo := filepath.Join(cfg.CacheRoot, "admin-console.tsbuildinfo")
	return runParallel([]taskSpec{
		{Name: "console tsc", Run: func() ([]byte, error) {
			return execCmd("admin-console", nil, tscBin(), "--noEmit", "--incremental", "--tsBuildInfoFile", tsInfo)
		}},
		{Name: "console vitest", Run: func() ([]byte, error) {
			return execCmd("admin-console", nil, vitestBin(), "run",
				"--pool=threads",
				"--minWorkers=1",
				fmt.Sprintf("--maxWorkers=%d", cfg.VitestWorkers),
				fmt.Sprintf("--testTimeout=%d", cfg.VitestTimeoutMS))
		}},
	})
}

func runConsoleFast(cfg verifyConfig, relFiles []string) ([]byte, error) {
	_ = ensureNodeDeps("admin-console")
	tsInfo := filepath.Join(cfg.CacheRoot, "admin-console.tsbuildinfo")
	var tasks []taskSpec
	tasks = append(tasks, taskSpec{
		Name: "console tsc",
		Run: func() ([]byte, error) {
			return execCmd("admin-console", nil, tscBin(), "--noEmit", "--incremental", "--tsBuildInfoFile", tsInfo)
		},
	})
	tasks = append(tasks, taskSpec{
		Name: "console vitest related",
		Run: func() ([]byte, error) {
			args := []string{
				"related", "--run", "--passWithNoTests",
				"--pool=threads",
				"--minWorkers=1",
				fmt.Sprintf("--maxWorkers=%d", cfg.VitestWorkers),
				fmt.Sprintf("--testTimeout=%d", cfg.VitestTimeoutMS),
			}
			args = append(args, relFiles...)
			return execCmd("admin-console", nil, vitestBin(), args...)
		},
	})
	if code := runParallel(tasks); code != 0 {
		return nil, fmt.Errorf("console fast checks failed")
	}
	return nil, nil
}

func runAll(cfg verifyConfig) int {
	half := cfg.CPUs / 2
	if half < 2 {
		half = 2
	}
	if os.Getenv("AEGIS_GO_PARALLEL") == "" {
		cfg.GoParallel = half
	}
	if os.Getenv("AEGIS_VITEST_WORKERS") == "" {
		cfg.VitestWorkers = half
	}
	return runParallel([]taskSpec{
		{Name: "go", Run: func() ([]byte, error) {
			if runGoAll(cfg) != 0 {
				return nil, fmt.Errorf("go failed")
			}
			return nil, nil
		}},
		{Name: "node", Run: func() ([]byte, error) { return runNodeTests(cfg, nil) }},
		{Name: "console", Run: func() ([]byte, error) {
			if runConsoleAll(cfg) != 0 {
				return nil, fmt.Errorf("console failed")
			}
			return nil, nil
		}},
	})
}

func runFast(cfg verifyConfig) int {
	if strings.EqualFold(strings.TrimSpace(os.Getenv("AEGIS_VERIFY_MODE")), "all") {
		return runAll(cfg)
	}
	files, ok := detectChangedFiles()
	if !ok {
		return runAll(cfg)
	}
	plan := planAffected(files)
	if plan.FallbackAll {
		return runAll(cfg)
	}
	if plan.Empty() {
		fmt.Println("no Go, Node, or Admin Console files changed; skipping full verify")
		return 0
	}
	var tasks []taskSpec
	if plan.GoAll {
		tasks = append(tasks, taskSpec{Name: "go (all)", Run: func() ([]byte, error) {
			if runGoAll(cfg) != 0 {
				return nil, fmt.Errorf("go failed")
			}
			return nil, nil
		}})
	} else if len(plan.GoDirs) > 0 {
		dirs := plan.GoDirs
		tasks = append(tasks, taskSpec{Name: "go (affected)", Run: func() ([]byte, error) {
			return runGoFast(cfg, dirs)
		}})
	}
	if plan.NodeAll {
		tasks = append(tasks, taskSpec{Name: "node (all)", Run: func() ([]byte, error) { return runNodeTests(cfg, nil) }})
	} else if len(plan.NodeFiles) > 0 {
		nodeTests := selectAffectedNodeTests(plan.NodeFiles)
		tasks = append(tasks, taskSpec{Name: "node (affected)", Run: func() ([]byte, error) { return runNodeTests(cfg, nodeTests) }})
	}
	if plan.ConsoleAll {
		tasks = append(tasks, taskSpec{Name: "console (all)", Run: func() ([]byte, error) {
			if runConsoleAll(cfg) != 0 {
				return nil, fmt.Errorf("console failed")
			}
			return nil, nil
		}})
	} else if len(plan.ConsoleFiles) > 0 {
		cFiles := plan.ConsoleFiles
		tasks = append(tasks, taskSpec{Name: "console (related)", Run: func() ([]byte, error) {
			return runConsoleFast(cfg, cFiles)
		}})
	}
	return runParallel(tasks)
}

func runChangedTests(cfg verifyConfig) int {
	raw := cleanFileList(strings.Split(os.Getenv("AEGIS_TEST_FILES"), "\n"))
	goDirSet := map[string]struct{}{}
	var nodeTests, consoleTests []string
	for _, f := range raw {
		switch {
		case strings.HasSuffix(f, "_test.go"):
			dir := filepath.ToSlash(filepath.Dir(f))
			if dir == "." {
				goDirSet["."] = struct{}{}
			} else {
				goDirSet["./"+dir] = struct{}{}
			}
		case strings.HasPrefix(f, "admin-console/") && (strings.HasSuffix(f, ".test.ts") || strings.HasSuffix(f, ".test.tsx")):
			consoleTests = append(consoleTests, strings.TrimPrefix(f, "admin-console/"))
		case strings.HasSuffix(f, ".mjs"):
			nodeTests = append(nodeTests, f)
		}
	}
	var goDirs []string
	for d := range goDirSet {
		goDirs = append(goDirs, d)
	}
	if len(goDirs)+len(nodeTests)+len(consoleTests) == 0 {
		fmt.Fprintln(os.Stderr, "no test file that this script can run")
		return 0
	}
	var tasks []taskSpec
	if len(goDirs) > 0 {
		args := append([]string{"test", "-count=1", "-p", strconv.Itoa(cfg.GoParallel)}, goDirs...)
		tasks = append(tasks, taskSpec{Name: "prove go", Run: func() ([]byte, error) {
			return execCmd("", goEnvDrop(cfg), "go", args...)
		}})
	}
	if len(nodeTests) > 0 {
		tasks = append(tasks, taskSpec{Name: "prove node", Run: func() ([]byte, error) {
			return runNodeTests(cfg, nodeTests)
		}})
	}
	if len(consoleTests) > 0 {
		tasks = append(tasks, taskSpec{Name: "prove console", Run: func() ([]byte, error) {
			_ = ensureNodeDeps("admin-console")
			args := append([]string{"run", fmt.Sprintf("--testTimeout=%d", cfg.VitestTimeoutMS)}, consoleTests...)
			return execCmd("admin-console", nil, vitestBin(), args...)
		}})
	}
	return runParallel(tasks)
}

func main() {
	setupEnv()
	mode := "all"
	var rest []string
	if len(os.Args) > 1 {
		mode = os.Args[1]
		rest = os.Args[2:]
	}
	if mode == "risk" {
		os.Exit(runRiskCmd(rest))
	}
	cfg := loadConfig()
	switch mode {
	case "changed-tests", "prove":
		os.Exit(runChangedTests(cfg))
	case "fast", "changed":
		os.Exit(runFast(cfg))
	case "go":
		os.Exit(runGoAll(cfg))
	case "node":
		out, err := runNodeTests(cfg, nil)
		_, _ = os.Stdout.Write(out)
		if err != nil {
			os.Exit(1)
		}
		os.Exit(0)
	case "console":
		os.Exit(runConsoleAll(cfg))
	case "all":
		os.Exit(runAll(cfg))
	default:
		fmt.Fprintf(os.Stderr, "usage: %s [fast|changed|changed-tests|prove|go|node|console|all|risk]\n", os.Args[0])
		os.Exit(2)
	}
}
