package main

import (
	_ "embed"
	"flag"
	"fmt"
	"log"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	mydotnet "github.com/wwiinnddyy/MyDotNET"
)

//go:embed mydotnet.json
var manifest []byte

const (
	serviceGoPing            uint32 = 1001
	serviceDotNetRuntimeInfo uint32 = 2001
)

func main() {
	modeFlag := flag.String("mode", "", "optional override: jit or aot (defaults to mydotnet.json devMode/releaseMode)")
	flag.Parse()

	var opts []mydotnet.ManifestOption
	if *modeFlag != "" {
		opts = append(opts, mydotnet.WithMode(mydotnet.Mode(*modeFlag)))
	}

	rt, err := mydotnet.LoadManifest(manifest, opts...)
	if err != nil {
		log.Fatalf("load .NET runtime: %v", err)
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
	info := mydotnet.DecodeString(infoBytes)
	log.Printf("Connected to .NET backend: %s", info)

	// Register a native Go mygo/ui component embedded inside C#'s CounterView
	rt.Slot("go-badge", func(props string) {
		ui.Row().Style(style.Gap(6)).Children(func() {
			ui.Text(fmt.Sprintf("[Go Native Slot] %s", props)).Style(style.Of(style.FontSize(12), style.FontWeight(style.Bold)))
		})
	})

	mygo.App.WhenReady(func() {
		mygo.NewWindow(mygo.WindowOptions{
			Title:   fmt.Sprintf("MyDotNET Hybrid (%s)", info),
			Width:   460,
			Height:  420,
			Content: rt.View(1),
		})
	})
	if err := mygo.App.Run(); err != nil {
		log.Fatal(err)
	}
}
