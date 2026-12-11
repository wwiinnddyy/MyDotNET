package main

import (
	_ "embed"
	"flag"
	"fmt"
	"log"
	"runtime"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	mydotnet "github.com/wwiinnddyy/MyDotNET"
)

//go:embed mydotnet.json
var manifest []byte

const (
	serviceGoSystemInfo      uint32 = 1001
	serviceDotNetRuntimeInfo uint32 = 2001
)

func main() {
	modeFlag := flag.String("mode", "", "optional override: jit or aot")
	flag.Parse()

	var opts []mydotnet.ManifestOption
	if *modeFlag != "" {
		opts = append(opts, mydotnet.WithMode(mydotnet.Mode(*modeFlag)))
	}

	rt, err := mydotnet.LoadManifest(manifest, opts...)
	if err != nil {
		log.Fatalf("load GalleryApp: %v", err)
	}

	// Go backend service callable synchronously from C# Gallery UI
	rt.Handle(serviceGoSystemInfo, func(req []byte) ([]byte, error) {
		payload := mydotnet.DecodeString(req)
		reply := fmt.Sprintf(
			"Go %s (%s/%s) | Goroutines: %d | %s | Req: [%s]",
			runtime.Version(), runtime.GOOS, runtime.GOARCH,
			runtime.NumGoroutine(), time.Now().Format("15:04:05"), payload,
		)
		return mydotnet.EncodeString(reply), nil
	})

	infoBytes, err := rt.Invoke(serviceDotNetRuntimeInfo, nil)
	if err != nil {
		log.Fatalf("invoke .NET runtime info: %v", err)
	}
	info := mydotnet.DecodeString(infoBytes)
	log.Printf("MyDotNET Gallery connected: %s", info)

	// Native Go reactive component embedded inside C#'s Hybrid page via GoSlot
	goClicks := ui.NewSignal(0)
	rt.Slot("go-native-panel", func(props string) {
		ui.Column().Style(style.Gap(8)).Children(func() {
			ui.Row().Style(style.Gap(8)).Children(func() {
				ui.Badge("Pure Go Reactive Slot")
				ui.Text(fmt.Sprintf("Props from C#: %s", props)).Style(style.FontSize(12))
			})
			ui.Row().Style(style.Gap(8)).Children(func() {
				ui.PrimaryButton("Increment Go Signal").OnClick(func() {
					goClicks.Update(func(v int) int { return v + 1 })
				})
				ui.Textf("Go-owned Signal count: %d", goClicks).Style(style.Of(style.FontSize(13), style.FontWeight(style.Bold)))
			})
		})
	})

	mygo.App.WhenReady(func() {
		mygo.NewWindow(mygo.WindowOptions{
			Title:   fmt.Sprintf("MyDotNET Native UI Gallery (%s)", info),
			Width:   920,
			Height:  640,
			Content: rt.View(1),
		})
	})
	if err := mygo.App.Run(); err != nil {
		log.Fatal(err)
	}
}
