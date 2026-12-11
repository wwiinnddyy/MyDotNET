package main

import (
	"flag"
	"fmt"
	"log"
	"path/filepath"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"mydotnet/host/abi"
	"mydotnet/host/loader"
	"mydotnet/host/uibridge"
)

const (
	serviceGoPing            uint32 = 1001
	serviceDotNetRuntimeInfo uint32 = 2001
)

func main() {
	modeFlag := flag.String("mode", "jit", "dotnet runtime mode: jit or aot")
	jitDir := flag.String("jit-dir", filepath.Join("examples", "counter-hybrid", "dotnet", "CounterApp", "bin", "Debug", "net11.0"), "directory containing JIT CounterApp.dll")
	aotPath := flag.String("aot-path", filepath.Join("examples", "counter-hybrid", "dotnet", "CounterApp", "bin", "Release", "net11.0", "win-x64", "publish", "CounterApp.dll"), "path to Native AOT CounterApp.dll")
	flag.Parse()

	cfg := loader.Config{Mode: loader.Mode(*modeFlag)}
	if cfg.Mode == loader.ModeAOT {
		cfg.AOTPath = *aotPath
	} else {
		cfg.RuntimeConfigPath = filepath.Join(*jitDir, "CounterApp.runtimeconfig.json")
		cfg.AssemblyPath = filepath.Join(*jitDir, "CounterApp.dll")
		cfg.EntryTypeName = "CounterApp.NativeEntry, CounterApp"
	}

	host, err := abi.NewHost(cfg)
	if err != nil {
		log.Fatalf("load .NET host (%s): %v", cfg.Mode, err)
	}

	// Register Go backend service callable from C# UI
	host.RegisterService(serviceGoPing, func(req []byte) ([]byte, error) {
		msg := abi.DecodeString(req)
		return abi.EncodeString("Go backend replied to [" + msg + "]"), nil
	})

	// Call .NET backend service from Go
	infoBytes, err := host.Invoke(serviceDotNetRuntimeInfo, nil)
	if err != nil {
		log.Fatalf("invoke .NET service: %v", err)
	}
	log.Printf("Connected to .NET backend: %s", abi.DecodeString(infoBytes))

	bridge := uibridge.NewBridge(host)
	// Register a native Go mygo/ui component embedded inside C#'s CounterView
	bridge.RegisterGoSlot("go-badge", func(c *ui.Context, props string) {
		ui.Row(c).Gap(6).Children(func() {
			ui.Text(c, fmt.Sprintf("[Go Native Slot] %s", props)).FontSize(12).Bold()
		})
	})

	mygo.App.WhenReady(func() {
		mygo.NewWindow(mygo.WindowOptions{
			Title:   fmt.Sprintf("MyDotNET Hybrid (%s)", cfg.Mode),
			Width:   460,
			Height:  340,
			Content: bridge.View(1),
		})
	})
	if err := mygo.App.Run(); err != nil {
		log.Fatal(err)
	}
}
