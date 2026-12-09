package machine

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

// The DRM class lists every vendor's card once: AMD's with its memory, Intel's, and NVIDIA's only when nvidia-smi listed none.
func TestDRMGPUsListEachVendorOnce(t *testing.T) {
	root := t.TempDir()
	card := func(name, vendor, vram string) {
		dev := filepath.Join(root, "devices", name)
		if err := os.MkdirAll(dev, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dev, "vendor"), []byte(vendor+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if vram != "" {
			if err := os.WriteFile(filepath.Join(dev, "mem_info_vram_total"), []byte(vram+"\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		for _, link := range []string{name, name + "-DP-1"} { // a connector shares its card's device
			d := filepath.Join(root, "drm", link)
			if err := os.MkdirAll(d, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(dev, filepath.Join(d, "device")); err != nil {
				t.Fatal(err)
			}
		}
	}
	card("card0", "0x10de", "")
	card("card1", "0x1002", "17163091968")
	card("card2", "0x8086", "")
	drm := filepath.Join(root, "drm")
	if got, want := drmGPUs(drm, true), []string{"AMD GPU, 16 GiB", "Intel GPU"}; !reflect.DeepEqual(got, want) {
		t.Errorf("beside nvidia-smi's list: %q, want %q", got, want)
	}
	if got, want := drmGPUs(drm, false), []string{"NVIDIA GPU", "AMD GPU, 16 GiB", "Intel GPU"}; !reflect.DeepEqual(got, want) {
		t.Errorf("without nvidia-smi: %q, want %q", got, want)
	}
}
