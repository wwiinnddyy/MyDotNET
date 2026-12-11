package mydotnet

import (
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// Manifest declares a .NET 11 module bundled with a MyGo application (mydotnet.json).
type Manifest struct {
	Name            string `json:"name"`
	Project         string `json:"project"`                   // Relative path to .csproj from the Go package dir
	Entry           string `json:"entry"`                     // e.g. "CounterApp.NativeEntry, CounterApp"
	DevMode         Mode   `json:"devMode,omitempty"`         // Default: "jit"
	ReleaseMode     Mode   `json:"releaseMode,omitempty"`     // Default: "aot"
	TargetFramework string `json:"targetFramework,omitempty"` // Default: "net11.0"
}

// ManifestOption customizes LoadManifest behavior.
type ManifestOption func(*manifestOptions)

type manifestOptions struct {
	baseDir   string
	mode      Mode
	autoBuild *bool
}

// WithBaseDir overrides the base directory used to resolve relative paths in mydotnet.json.
func WithBaseDir(dir string) ManifestOption {
	return func(o *manifestOptions) { o.baseDir = dir }
}

// WithMode explicitly forces ModeJIT or ModeAOT (overridden by MYDOTNET_MODE env if set).
func WithMode(mode Mode) ManifestOption {
	return func(o *manifestOptions) { o.mode = mode }
}

// WithAutoBuild explicitly enables or disables dev-time incremental dotnet build/publish.
func WithAutoBuild(enabled bool) ManifestOption {
	return func(o *manifestOptions) { o.autoBuild = &enabled }
}

// ParseManifest parses mydotnet.json bytes and applies sensible defaults.
func ParseManifest(data []byte) (Manifest, error) {
	var m Manifest
	if err := json.Unmarshal(data, &m); err != nil {
		return Manifest{}, fmt.Errorf("mydotnet: parse manifest: %w", err)
	}
	if m.Name == "" {
		return Manifest{}, fmt.Errorf("mydotnet: manifest.name is required")
	}
	if m.DevMode == "" {
		m.DevMode = ModeJIT
	}
	if m.ReleaseMode == "" {
		m.ReleaseMode = ModeAOT
	}
	if m.TargetFramework == "" {
		m.TargetFramework = "net11.0"
	}
	return m, nil
}

// LoadManifest loads a .NET 11 module declared in an embedded mydotnet.json.
//
// Resolution order:
//  1. Packaged MyGo resources (next to executable / resources/<goos>-<goarch>/mydotnet/<name>/)
//  2. Development workspace (.csproj exists): resolves bin/Debug (JIT) or bin/Release/<rid>/publish (AOT),
//     and automatically runs incremental `dotnet build` / `dotnet publish` when missing or stale.
func LoadManifest(manifestJSON []byte, opts ...ManifestOption) (*Runtime, error) {
	m, err := ParseManifest(manifestJSON)
	if err != nil {
		return nil, err
	}

	var cfg manifestOptions
	for _, opt := range opts {
		opt(&cfg)
	}
	if cfg.baseDir == "" {
		// Detect caller's source directory (works for `go run`, `mygo dev`, `go test`)
		if _, file, _, ok := runtime.Caller(1); ok && file != "" {
			cfg.baseDir = filepath.Dir(file)
		}
	}

	// Determine effective mode: env MYDOTNET_MODE > WithMode > dev/release default
	mode := cfg.mode
	if envMode := strings.ToLower(strings.TrimSpace(os.Getenv("MYDOTNET_MODE"))); envMode != "" {
		mode = Mode(envMode)
	}

	autoBuild := true
	if cfg.autoBuild != nil {
		autoBuild = *cfg.autoBuild
	}
	if envAB := strings.TrimSpace(os.Getenv("MYDOTNET_AUTOBUILD")); envAB == "0" || strings.EqualFold(envAB, "false") {
		autoBuild = false
	}

	csprojPath := ""
	if cfg.baseDir != "" && m.Project != "" {
		candidate := filepath.Join(cfg.baseDir, filepath.FromSlash(m.Project))
		if fileExists(candidate) {
			csprojPath = candidate
		}
	}

	isDev := csprojPath != ""
	if mode == "" {
		if isDev {
			mode = m.DevMode
		} else {
			mode = m.ReleaseMode
		}
	}

	// 1. Check packaged resource locations first (release bundles or staged `mygo build` resources)
	if loadOpts, ok := findPackagedArtifact(m, mode, cfg.baseDir); ok && (!isDev || !autoBuild) {
		return Load(loadOpts)
	}

	// 2. Development workspace resolution + incremental AutoBuild
	if isDev {
		loadOpts, err := resolveDevArtifact(m, mode, csprojPath, autoBuild)
		if err != nil {
			return nil, err
		}
		return Load(loadOpts)
	}

	// 3. Fallback: try packaged resources regardless of autoBuild flag
	if loadOpts, ok := findPackagedArtifact(m, mode, cfg.baseDir); ok {
		return Load(loadOpts)
	}

	return nil, fmt.Errorf("mydotnet: could not locate .NET 11 artifact for %q (mode=%s)", m.Name, mode)
}

// StageManifest builds the .NET 11 project for the given mode and copies artifacts into
// `<baseDir>/resources/<goos>-<goarch>/mydotnet/<name>/` so `mygo build` packages them natively.
func StageManifest(manifestPath string, mode Mode) (string, error) {
	data, err := os.ReadFile(manifestPath)
	if err != nil {
		return "", fmt.Errorf("mydotnet: read %s: %w", manifestPath, err)
	}
	m, err := ParseManifest(data)
	if err != nil {
		return "", err
	}

	baseDir := filepath.Dir(manifestPath)
	if mode == "" {
		mode = m.ReleaseMode
	}

	csprojPath := filepath.Join(baseDir, filepath.FromSlash(m.Project))
	if !fileExists(csprojPath) {
		return "", fmt.Errorf("mydotnet: csproj not found: %s", csprojPath)
	}

	projDir := filepath.Dir(csprojPath)
	if mode == ModeAOT {
		libName := nativeLibFilename(m.Name)
		src := filepath.Join(projDir, "bin", "Release", m.TargetFramework, currentRID(), "publish", libName)
		if needsRebuild(projDir, src) {
			if err := runDotNetBuild(csprojPath, mode); err != nil {
				return "", err
			}
		}
		destDir := filepath.Join(baseDir, "resources", runtime.GOOS+"-"+runtime.GOARCH, "mydotnet", m.Name)
		if err := os.RemoveAll(destDir); err != nil {
			return "", err
		}
		if err := os.MkdirAll(destDir, 0o755); err != nil {
			return "", err
		}
		if err := copyFile(src, filepath.Join(destDir, libName)); err != nil {
			return "", fmt.Errorf("mydotnet: stage AOT library: %w", err)
		}
		return destDir, nil
	}

	// JIT mode: copy build output (.dll, .runtimeconfig.json, .deps.json, referenced assemblies)
	srcDir := filepath.Join(projDir, "bin", "Debug", m.TargetFramework)
	asmPath := filepath.Join(srcDir, m.Name+".dll")
	rcfgPath := filepath.Join(srcDir, m.Name+".runtimeconfig.json")
	if needsRebuild(projDir, asmPath) || !fileExists(rcfgPath) {
		if err := runDotNetBuild(csprojPath, mode); err != nil {
			return "", err
		}
	}
	destDir := filepath.Join(baseDir, "resources", runtime.GOOS+"-"+runtime.GOARCH, "mydotnet", m.Name)
	if err := os.RemoveAll(destDir); err != nil {
		return "", err
	}
	if err := os.MkdirAll(destDir, 0o755); err != nil {
		return "", err
	}
	entries, err := os.ReadDir(srcDir)
	if err != nil {
		return "", fmt.Errorf("mydotnet: read JIT output %s: %w", srcDir, err)
	}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		if strings.HasSuffix(name, ".dll") || strings.HasSuffix(name, ".json") {
			if err := copyFile(filepath.Join(srcDir, name), filepath.Join(destDir, name)); err != nil {
				return "", err
			}
		}
	}
	return destDir, nil
}

func findPackagedArtifact(m Manifest, mode Mode, baseDir string) (Options, bool) {
	var dirs []string
	if exe, err := os.Executable(); err == nil {
		exeDir := filepath.Dir(exe)
		dirs = append(dirs,
			filepath.Join(exeDir, "resources", "mydotnet", m.Name),
			filepath.Join(exeDir, "mydotnet", m.Name),
			exeDir,
		)
	}
	if baseDir != "" {
		dirs = append(dirs,
			filepath.Join(baseDir, "resources", runtime.GOOS+"-"+runtime.GOARCH, "mydotnet", m.Name),
			filepath.Join(baseDir, "resources", "mydotnet", m.Name),
		)
	}

	for _, dir := range dirs {
		if mode == ModeAOT {
			p := filepath.Join(dir, nativeLibFilename(m.Name))
			if fileExists(p) {
				return Options{Mode: ModeAOT, AOTPath: p}, true
			}
		} else {
			asm := filepath.Join(dir, m.Name+".dll")
			rcfg := filepath.Join(dir, m.Name+".runtimeconfig.json")
			if fileExists(asm) && fileExists(rcfg) {
				return Options{
					Mode:              ModeJIT,
					RuntimeConfigPath: rcfg,
					AssemblyPath:      asm,
					EntryTypeName:     m.Entry,
				}, true
			}
		}
	}
	return Options{}, false
}

func resolveDevArtifact(m Manifest, mode Mode, csprojPath string, autoBuild bool) (Options, error) {
	projDir := filepath.Dir(csprojPath)
	if mode == ModeAOT {
		aotPath := filepath.Join(projDir, "bin", "Release", m.TargetFramework, currentRID(), "publish", nativeLibFilename(m.Name))
		if autoBuild && needsRebuild(projDir, aotPath) {
			if err := runDotNetBuild(csprojPath, ModeAOT); err != nil {
				return Options{}, err
			}
		}
		if !fileExists(aotPath) {
			return Options{}, fmt.Errorf("mydotnet: AOT artifact not found at %s (autoBuild=%v)", aotPath, autoBuild)
		}
		return Options{Mode: ModeAOT, AOTPath: aotPath}, nil
	}

	jitDir := filepath.Join(projDir, "bin", "Debug", m.TargetFramework)
	asmPath := filepath.Join(jitDir, m.Name+".dll")
	rcfgPath := filepath.Join(jitDir, m.Name+".runtimeconfig.json")
	if autoBuild && (needsRebuild(projDir, asmPath) || !fileExists(rcfgPath)) {
		if err := runDotNetBuild(csprojPath, ModeJIT); err != nil {
			return Options{}, err
		}
	}
	if !fileExists(asmPath) || !fileExists(rcfgPath) {
		return Options{}, fmt.Errorf("mydotnet: JIT artifact not found in %s (autoBuild=%v)", jitDir, autoBuild)
	}
	return Options{
		Mode:              ModeJIT,
		RuntimeConfigPath: rcfgPath,
		AssemblyPath:      asmPath,
		EntryTypeName:     m.Entry,
	}, nil
}

func needsRebuild(projDir, artifactPath string) bool {
	info, err := os.Stat(artifactPath)
	if err != nil {
		return true
	}
	artifactTime := info.ModTime()
	var newest time.Time
	_ = filepath.WalkDir(projDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			name := d.Name()
			if name == "bin" || name == "obj" || strings.HasPrefix(name, ".") {
				return filepath.SkipDir
			}
			return nil
		}
		ext := strings.ToLower(filepath.Ext(d.Name()))
		if ext == ".cs" || ext == ".csproj" || ext == ".props" {
			if fi, err := d.Info(); err == nil && fi.ModTime().After(newest) {
				newest = fi.ModTime()
			}
		}
		return nil
	})
	return newest.After(artifactTime)
}

func runDotNetBuild(csprojPath string, mode Mode) error {
	var args []string
	if mode == ModeAOT {
		args = []string{"publish", csprojPath, "-c", "Release", "-r", currentRID(), "-p:MyDotNetMode=aot"}
	} else {
		args = []string{"build", csprojPath}
	}
	cmd := exec.Command("dotnet", args...)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("mydotnet: dotnet %s failed: %w", strings.Join(args, " "), err)
	}
	return nil
}

func nativeLibFilename(name string) string {
	switch runtime.GOOS {
	case "windows":
		return name + ".dll"
	case "darwin":
		return name + ".dylib"
	default:
		return name + ".so"
	}
}

func currentRID() string {
	osName := runtime.GOOS
	if osName == "windows" {
		osName = "win"
	} else if osName == "darwin" {
		osName = "osx"
	}
	arch := runtime.GOARCH
	if arch == "amd64" {
		arch = "x64"
	}
	return osName + "-" + arch
}

func fileExists(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && !fi.IsDir()
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	defer out.Close()
	_, err = io.Copy(out, in)
	return err
}
