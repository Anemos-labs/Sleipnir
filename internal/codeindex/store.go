package codeindex

import (
	"bufio"
	"encoding/json"
	"io"
	"math"
	"os"
	"path/filepath"
	"sort"
)

// The vector file keeps the embeddings of chunks by the SHA-256 of the text that was embedded, for one embeddings model:
//
//	SLPCIDX1\n
//	{"version":1,"model":"provider/model","dims":1024,"count":N}\n
//	N records of 32 bytes of hash and dims bytes of vector
//
// A vector is kept at unit length and quantized to one signed byte per component (round(127·x)), a quarter of float32's size; the
// cosines it gives differ from the exact ones by well under what separates a match from a miss. Records are sorted by hash, so the
// same vectors make the same file. The file is replaced whole (a temporary file renamed over it); a file that is damaged, of
// another version, model or length of vector is read as empty and written again.

// magic starts a vector file.
const magic = "SLPCIDX1\n"

// fileVersion is the version of the vector file's layout.
const fileVersion = 1

// MaxVectors bounds the vectors a file keeps: past it, those of chunks the last search did not see are dropped first.
const MaxVectors = 60000

// fileHeader is the vector file's second line.
type fileHeader struct {
	Version int    `json:"version"`
	Model   string `json:"model"`
	Dims    int    `json:"dims"`
	Count   int    `json:"count"`
}

// quantize turns a unit vector into one signed byte per component.
func quantize(v []float32) []int8 {
	out := make([]int8, len(v))
	for i, x := range v {
		out[i] = int8(math.Round(math.Max(-1, math.Min(1, float64(x))) * 127))
	}
	return out
}

// dot is the cosine of the unit query vector q and the quantized unit vector v (0 when their lengths differ).
func dot(q []float32, v []int8) float64 {
	if len(q) != len(v) {
		return 0
	}
	var s float64
	for i, x := range v {
		s += float64(q[i]) * float64(x)
	}
	return s / 127
}

// loadVectors reads the vector file at path for model; a missing file, or one that is damaged or of another version or model,
// is no vectors (and no error: it is a cache).
func loadVectors(path, model string) (dims int, vecs map[[32]byte][]int8) {
	vecs = map[[32]byte][]int8{}
	f, err := os.Open(path)
	if err != nil {
		return 0, vecs
	}
	defer f.Close()
	r := bufio.NewReader(f)
	head := make([]byte, len(magic))
	if _, err := io.ReadFull(r, head); err != nil || string(head) != magic {
		return 0, vecs
	}
	line, err := r.ReadBytes('\n')
	if err != nil || len(line) > 4096 {
		return 0, vecs
	}
	var h fileHeader
	if json.Unmarshal(line, &h) != nil || h.Version != fileVersion || h.Model != model || h.Dims <= 0 || h.Dims > 1<<16 || h.Count < 0 || h.Count > MaxVectors {
		return 0, vecs
	}
	rec := make([]byte, 32+h.Dims)
	for i := 0; i < h.Count; i++ {
		if _, err := io.ReadFull(r, rec); err != nil {
			return 0, map[[32]byte][]int8{}
		}
		var k [32]byte
		copy(k[:], rec[:32])
		v := make([]int8, h.Dims)
		for j, b := range rec[32:] {
			v[j] = int8(b)
		}
		vecs[k] = v
	}
	return h.Dims, vecs
}

// saveVectors writes vecs as the vector file at path for model, atomically, readable by the user only.
func saveVectors(path, model string, dims int, vecs map[[32]byte][]int8) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	keys := make([][32]byte, 0, len(vecs))
	for k, v := range vecs {
		if len(v) == dims {
			keys = append(keys, k)
		}
	}
	sort.Slice(keys, func(a, b int) bool { return string(keys[a][:]) < string(keys[b][:]) })
	tmp, err := os.CreateTemp(filepath.Dir(path), ".vectors-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	w := bufio.NewWriterSize(tmp, 1<<20)
	h, _ := json.Marshal(fileHeader{Version: fileVersion, Model: model, Dims: dims, Count: len(keys)})
	w.WriteString(magic)
	w.Write(h)
	w.WriteByte('\n')
	buf := make([]byte, dims)
	for _, k := range keys {
		w.Write(k[:])
		for j, x := range vecs[k] {
			buf[j] = byte(x)
		}
		w.Write(buf)
	}
	if err := w.Flush(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmp.Name(), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}
