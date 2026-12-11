package main

import (
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"

	mydotnet "github.com/wwiinnddyy/MyDotNET"
)

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}

	subcmd := os.Args[1]
	fs := flag.NewFlagSet(subcmd, flag.ExitOnError)
	mode := fs.String("mode", "jit", "dotnet runtime mode: jit or aot")
	manifestPath := fs.String("manifest", filepath.Join("examples", "counter-hybrid", "mydotnet.json"), "path to mydotnet.json")
	project := fs.String("dotnet-proj", filepath.Join("examples", "counter-hybrid", "dotnet", "CounterApp", "CounterApp.csproj"), "path to .NET 11 csproj")
	appPkg := fs.String("go-pkg", "./examples/counter-hybrid", "Go main package to build/run")
	_ = fs.Parse(os.Args[2:])

	if *mode != "jit" && *mode != "aot" {
		fmt.Fprintf(os.Stderr, "invalid --mode %q (expected jit or aot)\n", *mode)
		os.Exit(2)
	}

	switch subcmd {
	case "stage":
		dest, err := mydotnet.StageManifest(*manifestPath, mydotnet.Mode(*mode))
		if err != nil {
			fmt.Fprintf(os.Stderr, "mydotnet stage failed: %v\n", err)
			os.Exit(1)
		}
		fmt.Printf("mydotnet stage (%s) -> %s\n", *mode, dest)

	case "build":
		if err := buildDotNet(*mode, *project); err != nil {
			fmt.Fprintf(os.Stderr, "mydotnet build failed: %v\n", err)
			os.Exit(1)
		}
		if err := runCmd("go", "build", *appPkg); err != nil {
			fmt.Fprintf(os.Stderr, "mydotnet go build failed: %v\n", err)
			os.Exit(1)
		}
		fmt.Printf("mydotnet build (%s) succeeded.\n", *mode)

	case "run":
		if err := buildDotNet(*mode, *project); err != nil {
			fmt.Fprintf(os.Stderr, "mydotnet build failed: %v\n", err)
			os.Exit(1)
		}
		if err := runCmd("go", "run", *appPkg, "-mode", *mode); err != nil {
			fmt.Fprintf(os.Stderr, "mydotnet run failed: %v\n", err)
			os.Exit(1)
		}

	default:
		usage()
		os.Exit(2)
	}
}

func buildDotNet(mode, csproj string) error {
	if mode == "jit" {
		return runCmd("dotnet", "build", csproj)
	}
	rid := currentRID()
	return runCmd(
		"dotnet", "publish", csproj,
		"-c", "Release",
		"-r", rid,
		"-p:MyDotNetMode=aot",
	)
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

func runCmd(name string, args ...string) error {
	fmt.Printf("+ %s %v\n", name, args)
	cmd := exec.Command(name, args...)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	cmd.Stdin = os.Stdin
	return cmd.Run()
}

func usage() {
	fmt.Println("mydotnet - MyGo + .NET 11 helper CLI")
	fmt.Println("Usage:")
	fmt.Println("  mydotnet stage --manifest <mydotnet.json> --mode aot|jit  # Stage artifacts into resources/<os>-<arch>/ for `mygo build`")
	fmt.Println("  mydotnet build --mode jit|aot [--dotnet-proj <csproj>] [--go-pkg <pkg>]")
	fmt.Println("  mydotnet run   --mode jit|aot [--dotnet-proj <csproj>] [--go-pkg <pkg>]")
}
