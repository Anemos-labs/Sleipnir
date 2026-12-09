//go:build linux

package machine

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// platformFacts reads the release (/etc/os-release), the processor's name (/proc/cpuinfo) and the machine's memory.
func platformFacts() (osName, cpu string, memory int64) {
	if b, err := os.ReadFile("/etc/os-release"); err == nil {
		for _, l := range strings.Split(string(b), "\n") {
			if v, ok := strings.CutPrefix(l, "PRETTY_NAME="); ok {
				osName = clean(strings.Trim(v, `"'`))
			}
		}
	}
	if b, err := os.ReadFile("/proc/cpuinfo"); err == nil {
		for _, l := range strings.Split(string(b), "\n") {
			k, v, ok := strings.Cut(l, ":")
			if ok && (strings.TrimSpace(k) == "model name" || strings.TrimSpace(k) == "Model") {
				cpu = clean(v)
				break
			}
		}
	}
	memory, _ = hostMemory()
	return osName, cpu, memory
}

// platformGPUs names the GPUs the kernel's display drivers list: AMD's with their memory, Intel's, and NVIDIA's when nvidia-smi
// listed none (haveNVIDIA false: the tool is missing or the card runs another driver), so that a card is never listed twice.
func platformGPUs(haveNVIDIA bool) []string { return drmGPUs("/sys/class/drm", haveNVIDIA) }

// drmGPUs is platformGPUs over the DRM class directory root. A device several connectors share is listed once.
func drmGPUs(root string, haveNVIDIA bool) []string {
	var l []string
	cards, _ := filepath.Glob(filepath.Join(root, "card[0-9]*", "device", "vendor"))
	seen := map[string]bool{}
	for _, v := range cards {
		dev := filepath.Dir(v)
		key := dev
		if r, err := filepath.EvalSymlinks(dev); err == nil {
			key = r
		}
		if seen[key] {
			continue
		}
		seen[key] = true
		b, err := os.ReadFile(v)
		if err != nil {
			continue
		}
		name := ""
		switch strings.TrimSpace(string(b)) {
		case "0x1002":
			name = "AMD GPU"
		case "0x8086":
			name = "Intel GPU"
		case "0x10de":
			if haveNVIDIA {
				continue
			}
			name = "NVIDIA GPU"
		default:
			continue
		}
		if vb, err := os.ReadFile(filepath.Join(dev, "mem_info_vram_total")); err == nil {
			if n, err := strconv.ParseInt(strings.TrimSpace(string(vb)), 10, 64); err == nil && n >= 1<<30 {
				name += ", " + Bytes(roundGiB(n))
			}
		}
		l = append(l, name)
	}
	return l
}
