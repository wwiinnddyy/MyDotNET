//go:build windows

package loader

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"unsafe"

	"github.com/ebitengine/purego"
)

const (
	hdtLoadAssemblyAndGetFunctionPointer = 5
	unmanagedCallersOnlyMethod           = ^uintptr(0) // (IntPtr)(-1)
)

func bindSymbolsFromPtrs(initPtr, invokePtr, renderPtr, dispatchPtr, freePtr uintptr) *Symbols {
	var s Symbols
	purego.RegisterFunc(&s.Init, initPtr)
	purego.RegisterFunc(&s.Invoke, invokePtr)
	purego.RegisterFunc(&s.Render, renderPtr)
	purego.RegisterFunc(&s.DispatchEvents, dispatchPtr)
	purego.RegisterFunc(&s.Free, freePtr)
	return &s
}

func loadAOT(dllPath string) (*Symbols, error) {
	absPath, err := filepath.Abs(dllPath)
	if err != nil {
		return nil, fmt.Errorf("loader(aot): abs path: %w", err)
	}
	dll, err := syscall.LoadDLL(absPath)
	if err != nil {
		return nil, fmt.Errorf("loader(aot): load %s: %w", absPath, err)
	}

	mustFind := func(name string) (uintptr, error) {
		p, err := dll.FindProc(name)
		if err != nil {
			return 0, fmt.Errorf("loader(aot): symbol %s not found in %s: %w", name, absPath, err)
		}
		return p.Addr(), nil
	}

	initPtr, err := mustFind("mydotnet_init")
	if err != nil {
		return nil, err
	}
	invokePtr, err := mustFind("mydotnet_invoke")
	if err != nil {
		return nil, err
	}
	renderPtr, err := mustFind("mydotnet_render")
	if err != nil {
		return nil, err
	}
	dispatchPtr, err := mustFind("mydotnet_dispatch_events")
	if err != nil {
		return nil, err
	}
	freePtr, err := mustFind("mydotnet_free")
	if err != nil {
		return nil, err
	}

	return bindSymbolsFromPtrs(initPtr, invokePtr, renderPtr, dispatchPtr, freePtr), nil
}

func loadJIT(cfg Config) (*Symbols, error) {
	fxrPath := cfg.HostFxrPath
	if fxrPath == "" {
		var err error
		fxrPath, err = discoverHostFxr(filepath.Dir(cfg.AssemblyPath))
		if err != nil {
			return nil, err
		}
	}

	fxrDLL, err := syscall.LoadDLL(fxrPath)
	if err != nil {
		return nil, fmt.Errorf("loader(jit): load hostfxr %s: %w", fxrPath, err)
	}

	initForConfigProc, err := fxrDLL.FindProc("hostfxr_initialize_for_runtime_config")
	if err != nil {
		return nil, fmt.Errorf("loader(jit): find hostfxr_initialize_for_runtime_config: %w", err)
	}
	getDelegateProc, err := fxrDLL.FindProc("hostfxr_get_runtime_delegate")
	if err != nil {
		return nil, fmt.Errorf("loader(jit): find hostfxr_get_runtime_delegate: %w", err)
	}

	absConfig, err := filepath.Abs(cfg.RuntimeConfigPath)
	if err != nil {
		return nil, err
	}
	absAsm, err := filepath.Abs(cfg.AssemblyPath)
	if err != nil {
		return nil, err
	}

	configUTF16, err := syscall.UTF16PtrFromString(absConfig)
	if err != nil {
		return nil, err
	}

	var hostHandle uintptr
	r1, _, _ := initForConfigProc.Call(
		uintptr(unsafe.Pointer(configUTF16)),
		0,
		uintptr(unsafe.Pointer(&hostHandle)),
	)
	rc := int32(r1)
	// 0 = Success, 1 = Success_HostAlreadyInitialized, 2 = Success_DifferentRuntimeProperties
	if rc < 0 || hostHandle == 0 {
		return nil, fmt.Errorf("loader(jit): hostfxr_initialize_for_runtime_config(%s) failed: 0x%x", absConfig, uint32(rc))
	}

	var loadAsmFnPtr uintptr
	r1, _, _ = getDelegateProc.Call(
		hostHandle,
		hdtLoadAssemblyAndGetFunctionPointer,
		uintptr(unsafe.Pointer(&loadAsmFnPtr)),
	)
	if int32(r1) < 0 || loadAsmFnPtr == 0 {
		return nil, fmt.Errorf("loader(jit): hostfxr_get_runtime_delegate failed: 0x%x", uint32(int32(r1)))
	}

	var loadAsmAndGetFn func(asmPath, typeName, methodName, delegateTypeName, reserved, delegateOut uintptr) int32
	purego.RegisterFunc(&loadAsmAndGetFn, loadAsmFnPtr)

	asmUTF16, err := syscall.UTF16PtrFromString(absAsm)
	if err != nil {
		return nil, err
	}
	typeUTF16, err := syscall.UTF16PtrFromString(cfg.EntryTypeName)
	if err != nil {
		return nil, err
	}

	getManagedFn := func(methodName string) (uintptr, error) {
		mUTF16, err := syscall.UTF16PtrFromString(methodName)
		if err != nil {
			return 0, err
		}
		var fnPtr uintptr
		code := loadAsmAndGetFn(
			uintptr(unsafe.Pointer(asmUTF16)),
			uintptr(unsafe.Pointer(typeUTF16)),
			uintptr(unsafe.Pointer(mUTF16)),
			unmanagedCallersOnlyMethod,
			0,
			uintptr(unsafe.Pointer(&fnPtr)),
		)
		if code != 0 || fnPtr == 0 {
			return 0, fmt.Errorf("loader(jit): load %s.%s failed: 0x%x", cfg.EntryTypeName, methodName, uint32(code))
		}
		return fnPtr, nil
	}

	initPtr, err := getManagedFn("Init")
	if err != nil {
		return nil, err
	}
	invokePtr, err := getManagedFn("Invoke")
	if err != nil {
		return nil, err
	}
	renderPtr, err := getManagedFn("Render")
	if err != nil {
		return nil, err
	}
	dispatchPtr, err := getManagedFn("DispatchEvents")
	if err != nil {
		return nil, err
	}
	freePtr, err := getManagedFn("Free")
	if err != nil {
		return nil, err
	}

	return bindSymbolsFromPtrs(initPtr, invokePtr, renderPtr, dispatchPtr, freePtr), nil
}

// discoverHostFxr checks self-contained runtime next to the assembly first,
// then falls back to system-installed .NET runtime (preferring .NET 11+).
func discoverHostFxr(appDir string) (string, error) {
	// 1. Self-contained hostfxr next to assembly
	local := filepath.Join(appDir, "hostfxr.dll")
	if _, err := os.Stat(local); err == nil {
		return local, nil
	}

	// 2. DOTNET_ROOT or Program Files\dotnet
	roots := []string{}
	if envRoot := os.Getenv("DOTNET_ROOT"); envRoot != "" {
		roots = append(roots, envRoot)
	}
	if pf := os.Getenv("ProgramFiles"); pf != "" {
		roots = append(roots, filepath.Join(pf, "dotnet"))
	}
	roots = append(roots, `C:\Program Files\dotnet`)

	for _, root := range roots {
		fxrDir := filepath.Join(root, "host", "fxr")
		entries, err := os.ReadDir(fxrDir)
		if err != nil {
			continue
		}
		var versions []string
		for _, e := range entries {
			if e.IsDir() {
				versions = append(versions, e.Name())
			}
		}
		sort.Slice(versions, func(i, j int) bool {
			// Prefer 11.x first, then descending lexicographically
			i11 := strings.HasPrefix(versions[i], "11.")
			j11 := strings.HasPrefix(versions[j], "11.")
			if i11 != j11 {
				return i11
			}
			return versions[i] > versions[j]
		})
		for _, v := range versions {
			candidate := filepath.Join(fxrDir, v, "hostfxr.dll")
			if _, err := os.Stat(candidate); err == nil {
				return candidate, nil
			}
		}
	}

	return "", fmt.Errorf("loader(jit): could not locate hostfxr.dll (checked %s and system dotnet roots)", appDir)
}
