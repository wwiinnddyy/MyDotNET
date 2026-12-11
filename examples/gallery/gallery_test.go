package main

import (
	"bytes"
	"encoding/binary"
	"os"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	mydotnet "github.com/wwiinnddyy/MyDotNET"
)

func TestGalleryAllPagesEndToEnd(t *testing.T) {
	mode := os.Getenv("MYDOTNET_TEST_MODE")
	if mode == "" {
		mode = "jit"
	}

	rt, err := mydotnet.LoadManifest(manifest, mydotnet.WithMode(mydotnet.Mode(mode)))
	if err != nil {
		t.Fatalf("LoadManifest(%s): %v", mode, err)
	}

	var goCalled bool
	rt.Handle(serviceGoSystemInfo, func(req []byte) ([]byte, error) {
		goCalled = true
		return mydotnet.EncodeString("Go backend ok: " + mydotnet.DecodeString(req)), nil
	})

	infoBytes, err := rt.Invoke(serviceDotNetRuntimeInfo, nil)
	if err != nil {
		t.Fatalf("Invoke(.NET info): %v", err)
	}
	info := mydotnet.DecodeString(infoBytes)
	t.Logf("Gallery runtime: %s", info)
	if !strings.HasPrefix(info, strings.ToUpper(mode)+"|") {
		t.Fatalf("unexpected runtime prefix: %s", info)
	}

	var slotRenderedProps string
	rt.Slot("go-native-panel", func(props string) {
		slotRenderedProps = props
		ui.Text("GoSlot: " + props)
	})

	tester := ui.NewTester(func() {
		rt.Mount(1)
	}, 920, 640)

	// Render all 5 tabs via nav click handlers (handlerIds 0..4 are the 5 sidebar nav buttons)
	expectedTitles := []string{
		"Overview",
		"Buttons & Actions",
		"Inputs & Forms",
		"Layout & Feedback",
		"Hybrid (Go + .NET 11)",
	}
	for tab := uint32(0); tab < 5; tab++ {
		if tab > 0 {
			if err := rt.DispatchEventsRaw(1, clickEvent(tab)); err != nil {
				t.Fatalf("switch to tab %d: %v", tab, err)
			}
		}
		tester.Frame()
		buf, _, err := rt.RenderRaw(1, true)
		if err != nil {
			t.Fatalf("RenderRaw tab %d: %v", tab, err)
		}
		if !bytes.Contains(buf, []byte(expectedTitles[tab])) {
			t.Fatalf("tab %d expected title %q in command buffer", tab, expectedTitles[tab])
		}
	}

	// On Hybrid tab (tab 4): verify GoSlot rendered and clicking Fetch Go button (handlerId 5) invokes Go service
	if !strings.Contains(slotRenderedProps, "clicks=0") {
		t.Fatalf("expected GoSlot to render on Hybrid tab, got props %q", slotRenderedProps)
	}
	if err := rt.DispatchEventsRaw(1, clickEvent(5)); err != nil {
		t.Fatalf("click Fetch Go button: %v", err)
	}
	if !goCalled {
		t.Fatalf("expected Fetch Go button to invoke Go backend service")
	}
}

func clickEvent(handlerID uint32) []byte {
	var b [5]byte
	b[0] = 1
	binary.LittleEndian.PutUint32(b[1:5], handlerID)
	return b[:]
}
