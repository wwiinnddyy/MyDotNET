package main

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"mydotnet/host/abi"
	"mydotnet/host/loader"
	"mydotnet/host/uibridge"
)

func TestHybridEndToEnd(t *testing.T) {
	mode := os.Getenv("MYDOTNET_TEST_MODE")
	if mode == "" {
		mode = "jit"
	}

	var cfg loader.Config
	if mode == "aot" {
		cfg = loader.Config{
			Mode:    loader.ModeAOT,
			AOTPath: filepath.Join("dotnet", "CounterApp", "bin", "Release", "net11.0", "win-x64", "publish", "CounterApp.dll"),
		}
	} else {
		jitDir := filepath.Join("dotnet", "CounterApp", "bin", "Debug", "net11.0")
		cfg = loader.Config{
			Mode:              loader.ModeJIT,
			RuntimeConfigPath: filepath.Join(jitDir, "CounterApp.runtimeconfig.json"),
			AssemblyPath:      filepath.Join(jitDir, "CounterApp.dll"),
			EntryTypeName:     "CounterApp.NativeEntry, CounterApp",
		}
	}

	host, err := abi.NewHost(cfg)
	if err != nil {
		t.Fatalf("NewHost(%s): %v", mode, err)
	}

	// 1. Register Go service callable from C#
	var goCalled bool
	host.RegisterService(serviceGoPing, func(req []byte) ([]byte, error) {
		goCalled = true
		msg := abi.DecodeString(req)
		return abi.EncodeString("Go backend replied to [" + msg + "]"), nil
	})

	// 2. Call .NET service from Go and verify runtime mode
	infoBytes, err := host.Invoke(serviceDotNetRuntimeInfo, nil)
	if err != nil {
		t.Fatalf("Invoke(.NET runtime info): %v", err)
	}
	info := abi.DecodeString(infoBytes)
	t.Logf("DotNet runtime info: %s", info)
	wantPrefix := strings.ToUpper(mode) + "|"
	if !strings.HasPrefix(info, wantPrefix) {
		t.Fatalf("expected runtime info prefix %q, got %q", wantPrefix, info)
	}

	// 3. First render: dirty -> must rebuild Command Buffer
	buf1, rebuilt1, err := host.Render(1, false)
	if err != nil || !rebuilt1 || len(buf1) == 0 {
		t.Fatalf("first Render failed: rebuilt=%v len=%d err=%v", rebuilt1, len(buf1), err)
	}
	if !bytes.Contains(buf1, []byte("count=0")) {
		t.Fatalf("expected initial GoSlot props count=0 in command buffer")
	}

	// 4. Second render without state change: must NOT rebuild (zero FFI UI recompute)
	_, rebuilt2, err := host.Render(1, false)
	if err != nil || rebuilt2 {
		t.Fatalf("expected clean frame not to rebuild, got rebuilt=%v err=%v", rebuilt2, err)
	}

	// 5. Simulate clicking Increment button (handlerId = 2: 0=decrement, 1=reset, 2=increment, 3=ping-go)
	if err := host.DispatchEvents(1, clickEventBytes(2)); err != nil {
		t.Fatalf("DispatchEvents(increment): %v", err)
	}
	buf3, rebuilt3, err := host.Render(1, false)
	if err != nil || !rebuilt3 {
		t.Fatalf("expected rebuild after [State] Count++, got rebuilt=%v err=%v", rebuilt3, err)
	}
	if !bytes.Contains(buf3, []byte("count=1")) {
		t.Fatalf("expected GoSlot props count=1 after increment")
	}

	// 6. Simulate clicking 'Ping Go' button (handlerId = 3) -> C# calls Go backend -> updates [State] GoReply
	if err := host.DispatchEvents(1, clickEventBytes(3)); err != nil {
		t.Fatalf("DispatchEvents(ping-go): %v", err)
	}
	if !goCalled {
		t.Fatalf("expected C# Ping Go click to invoke Go backend service")
	}
	buf4, rebuilt4, err := host.Render(1, false)
	if err != nil || !rebuilt4 {
		t.Fatalf("expected rebuild after GoReply update, got rebuilt=%v err=%v", rebuilt4, err)
	}
	wantReply := "Go backend replied to [hello-from-csharp:1]"
	if !bytes.Contains(buf4, []byte(wantReply)) {
		t.Fatalf("expected updated UI command buffer to contain %q", wantReply)
	}

	// 7. Verify uibridge replays Command Buffer + GoSlot onto real mygo/ui headless Tester
	var slotProps string
	bridge := uibridge.NewBridge(host)
	bridge.RegisterGoSlot("go-badge", func(c *ui.Context, props string) {
		slotProps = props
		ui.Text(c, "[Go Native Slot] "+props)
	})

	tester := ui.NewTester(func(c *ui.Context) {
		bridge.RenderView(c, 1)
	}, 460, 340)
	tester.Frame()
	if slotProps != "count=1" {
		t.Fatalf("expected GoSlot to render with props %q, got %q", "count=1", slotProps)
	}
}

func clickEventBytes(handlerID uint32) []byte {
	var b [5]byte
	b[0] = 1 // EventClick
	binary.LittleEndian.PutUint32(b[1:5], handlerID)
	return b[:]
}
