package main

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	mydotnet "github.com/wwiinnddyy/MyDotNET"
)

func TestHybridEndToEnd(t *testing.T) {
	mode := os.Getenv("MYDOTNET_TEST_MODE")
	if mode == "" {
		mode = "jit"
	}

	// Load directly via embedded mydotnet.json (zero hardcoded paths + incremental AutoBuild)
	rt, err := mydotnet.LoadManifest(manifest, mydotnet.WithMode(mydotnet.Mode(mode)))
	if err != nil {
		t.Fatalf("mydotnet.LoadManifest(%s): %v", mode, err)
	}

	// 1. Register Go service callable from C#
	var goCalled bool
	rt.Handle(serviceGoPing, func(req []byte) ([]byte, error) {
		goCalled = true
		msg := mydotnet.DecodeString(req)
		return mydotnet.EncodeString("Go backend replied to [" + msg + "]"), nil
	})

	// 2. Call .NET service from Go and verify runtime mode
	infoBytes, err := rt.Invoke(serviceDotNetRuntimeInfo, nil)
	if err != nil {
		t.Fatalf("Invoke(.NET runtime info): %v", err)
	}
	info := mydotnet.DecodeString(infoBytes)
	t.Logf("DotNet runtime info: %s", info)
	wantPrefix := strings.ToUpper(mode) + "|"
	if !strings.HasPrefix(info, wantPrefix) {
		t.Fatalf("expected runtime info prefix %q, got %q", wantPrefix, info)
	}

	// 3. First render: dirty -> must rebuild Command Buffer
	buf1, rebuilt1, err := rt.RenderRaw(1, false)
	if err != nil || !rebuilt1 || len(buf1) == 0 {
		t.Fatalf("first RenderRaw failed: rebuilt=%v len=%d err=%v", rebuilt1, len(buf1), err)
	}
	if !bytes.Contains(buf1, []byte("count=0;note=Hello MyGo + .NET 11")) {
		t.Fatalf("expected initial GoSlot props in command buffer")
	}

	// 4. Second render without state change: must NOT rebuild
	_, rebuilt2, err := rt.RenderRaw(1, false)
	if err != nil || rebuilt2 {
		t.Fatalf("expected clean frame not to rebuild, got rebuilt=%v err=%v", rebuilt2, err)
	}

	// 5. Click Increment (click handlerId = 2)
	if err := rt.DispatchEventsRaw(1, clickEventBytes(2)); err != nil {
		t.Fatalf("DispatchEventsRaw(increment): %v", err)
	}
	// 6. Simulate IME TextInput change (string handlerId = 0)
	if err := rt.DispatchEventsRaw(1, stringChangeEventBytes(0, "MyDotNET Phase 2B")); err != nil {
		t.Fatalf("DispatchEventsRaw(text-input): %v", err)
	}
	buf3, rebuilt3, err := rt.RenderRaw(1, false)
	if err != nil || !rebuilt3 {
		t.Fatalf("expected rebuild after Count++ & Note change, got rebuilt=%v err=%v", rebuilt3, err)
	}
	if !bytes.Contains(buf3, []byte("count=1;note=MyDotNET Phase 2B")) {
		t.Fatalf("expected updated GoSlot props with count=1 and new note")
	}

	// 7. Click 'Ping Go' (click handlerId = 3) -> C# calls Go backend with updated Count & Note
	if err := rt.DispatchEventsRaw(1, clickEventBytes(3)); err != nil {
		t.Fatalf("DispatchEventsRaw(ping-go): %v", err)
	}
	if !goCalled {
		t.Fatalf("expected C# Ping Go click to invoke Go backend service")
	}
	buf4, rebuilt4, err := rt.RenderRaw(1, false)
	if err != nil || !rebuilt4 {
		t.Fatalf("expected rebuild after GoReply update, got rebuilt=%v err=%v", rebuilt4, err)
	}
	wantReply := "Go backend replied to [hello-from-csharp:1:MyDotNET Phase 2B]"
	if !bytes.Contains(buf4, []byte(wantReply)) {
		t.Fatalf("expected updated UI command buffer to contain %q", wantReply)
	}

	// 8. Verify rt.Mount replays all generated widgets onto real mygo/ui Tester
	var slotProps string
	rt.Slot("go-badge", func(props string) {
		slotProps = props
		ui.Text("[Go Native Slot] " + props)
	})

	tester := ui.NewTester(func() {
		rt.Mount(1)
	}, 460, 420)
	tester.Frame()
	if slotProps != "count=1;note=MyDotNET Phase 2B" {
		t.Fatalf("expected GoSlot to render with props %q, got %q", "count=1;note=MyDotNET Phase 2B", slotProps)
	}

	// 9. Toggle Checkbox (bool handlerId = 0 -> false) -> GoInvalidateUI auto-rebuilds reactive ui.Dynamic and hides GoSlot
	if err := rt.DispatchEventsRaw(1, boolChangeEventBytes(0, false)); err != nil {
		t.Fatalf("DispatchEventsRaw(checkbox): %v", err)
	}
	buf5, rebuilt5, err := rt.RenderRaw(1, true)
	if err != nil || !rebuilt5 || !bytes.Contains(buf5, []byte("Go Native Slot hidden")) {
		t.Fatalf("expected GoSlot to hide after checkbox toggled off")
	}
}

func TestStageManifestLayout(t *testing.T) {
	if os.Getenv("MYDOTNET_TEST_STAGE") != "1" {
		t.Skip("set MYDOTNET_TEST_STAGE=1 to verify staging into resources/<os>-<arch>/")
	}
	dest, err := mydotnet.StageManifest("mydotnet.json", mydotnet.ModeAOT)
	if err != nil {
		t.Fatalf("StageManifest(aot): %v", err)
	}
	wantSuffix := filepath.Join("resources", runtime.GOOS+"-"+runtime.GOARCH, "mydotnet", "CounterApp")
	if !strings.HasSuffix(dest, wantSuffix) {
		t.Fatalf("expected staged path suffix %q, got %q", wantSuffix, dest)
	}
	t.Cleanup(func() { _ = os.RemoveAll("resources") })
}

func clickEventBytes(handlerID uint32) []byte {
	var b [5]byte
	b[0] = 1
	binary.LittleEndian.PutUint32(b[1:5], handlerID)
	return b[:]
}

func stringChangeEventBytes(handlerID uint32, val string) []byte {
	b := make([]byte, 9+len(val))
	b[0] = 2
	binary.LittleEndian.PutUint32(b[1:5], handlerID)
	binary.LittleEndian.PutUint32(b[5:9], uint32(len(val)))
	copy(b[9:], val)
	return b
}

func boolChangeEventBytes(handlerID uint32, val bool) []byte {
	var b [6]byte
	b[0] = 3
	binary.LittleEndian.PutUint32(b[1:5], handlerID)
	if val {
		b[5] = 1
	}
	return b[:]
}
