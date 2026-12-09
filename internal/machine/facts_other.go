//go:build !linux && !darwin && !windows

package machine

// platformFacts knows nothing more of this system than Go does.
func platformFacts() (osName, cpu string, memory int64) { return "", "", 0 }

// platformGPUs has nothing beyond nvidia-smi here.
func platformGPUs(bool) []string { return nil }
