package main

import (
	"flag"
	"fmt"
	"log"
	"path/filepath"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	mydotnet "github.com/wwiinnddyy/MyDotNET"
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

	opts := mydotnet.Options{Mode: mydotnet.Mode(*modeFlag)}
	if opts.Mode == mydotnet.ModeAOT {
		opts.AOTPath = *aotPath
	} else {
		opts.RuntimeConfigPath = filepath.Join(*jitDir, "CounterApp.runtimeconfig.json")
		opts.AssemblyPath = filepath.Join(*jitDir, "CounterApp.dll")
		opts.EntryTypeName = "CounterApp.NativeEntry, CounterApp"
	}

	rt, err := mydotnet.Load(opts)
	if err != nil {
		log.Fatalf("load .NET runtime (%s): %v", opts.Mode, err)
	}

	// Register Go backend service callable from C# UI
	rt.Handle(serviceGoPing, func(req []byte) ([]byte, error) {
		msg := mydotnet.DecodeString(req)
		return mydotnet.EncodeString("Go backend replied to [" + msg + "]"), nil
	})

	// Call .NET backend service from Go
	infoBytes, err := rt.Invoke(serviceDotNetRuntimeInfo, nil)
	if err != nil {
		log.Fatalf("invoke .NET service: %v", err)
	}
	log.Printf("Connected to .NET backend: %s", mydotnet.DecodeString(infoBytes))

	// Register a native Go mygo/ui component embedded inside C#'s CounterView
	rt.Slot("go-badge", func(c *ui.Context, props string) {
		ui.Row(c).Gap(6).Children(func() {
			ui.Text(c, fmt.Sprintf("[Go Native Slot] %s", props)).FontSize(12).Bold()
		})
	})

	mygo.App.WhenReady(func() {
		mygo.NewWindow(mygo.WindowOptions{
			Title:   fmt.Sprintf("MyDotNET Hybrid (%s)", opts.Mode),
			Width:   460,
			Height:  340,
			Content: rt.View(1),
		})
	})
	if err := mygo.App.Run(); err != nil {
		log.Fatal(err)
	}
}
