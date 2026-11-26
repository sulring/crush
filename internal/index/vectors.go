package index

import (
	"encoding/binary"
	"math"
	"slices"
	"sync"
)

// prepareVector truncates v to dims (Matryoshka models keep their meaning
// in the leading dimensions) and normalizes it to unit length. dims <= 0
// keeps every dimension.
func prepareVector(v []float32, dims int) []float32 {
	if dims > 0 && dims < len(v) {
		v = v[:dims]
	}
	out := make([]float32, len(v))
	var sum float64
	for _, x := range v {
		sum += float64(x) * float64(x)
	}
	if sum == 0 {
		return out
	}
	norm := float32(1 / math.Sqrt(sum))
	for i, x := range v {
		out[i] = x * norm
	}
	return out
}

// quantize encodes a unit vector as int8 values and one float32 scale:
// four times smaller than float32, with negligible loss for ranking.
func quantize(v []float32) []byte {
	var maxAbs float32
	for _, x := range v {
		maxAbs = max(maxAbs, float32(math.Abs(float64(x))))
	}
	scale := maxAbs / 127
	out := make([]byte, 4+len(v))
	binary.LittleEndian.PutUint32(out, math.Float32bits(scale))
	if scale == 0 {
		return out
	}
	for i, x := range v {
		out[4+i] = byte(int8(math.Round(float64(x / scale))))
	}
	return out
}

// vectorSet holds every embedded chunk text in memory for brute-force
// cosine search. At 1024 int8 dimensions, 100k vectors take about 100 MB
// and a search scans them in tens of milliseconds.
type vectorSet struct {
	mu     sync.RWMutex
	dims   int
	data   []int8
	scales []float32
	hashes []string
	row    map[string]int
}

func newVectorSet() *vectorSet {
	return &vectorSet{row: map[string]int{}}
}

// add stores an encoded vector. Vectors whose length differs from the
// first one (a model change in progress) are ignored.
func (s *vectorSet) add(hash string, blob []byte) {
	if len(blob) < 5 {
		return
	}
	dims := len(blob) - 4
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.dims == 0 {
		s.dims = dims
	}
	if dims != s.dims {
		return
	}
	scale := math.Float32frombits(binary.LittleEndian.Uint32(blob))
	if i, ok := s.row[hash]; ok {
		for j := range dims {
			s.data[i*dims+j] = int8(blob[4+j])
		}
		s.scales[i] = scale
		return
	}
	s.row[hash] = len(s.hashes)
	s.hashes = append(s.hashes, hash)
	s.scales = append(s.scales, scale)
	for j := range dims {
		s.data = append(s.data, int8(blob[4+j]))
	}
}

func (s *vectorSet) len() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.hashes)
}

func (s *vectorSet) has(hash string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	_, ok := s.row[hash]
	return ok
}

type scored struct {
	hash  string
	score float32
}

// search returns the k texts closest to the unit vector q.
func (s *vectorSet) search(q []float32, k int) []scored {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.dims == 0 || len(q) != s.dims || k <= 0 {
		return nil
	}
	top := make([]scored, 0, k+1)
	for i, h := range s.hashes {
		row := s.data[i*s.dims : (i+1)*s.dims]
		var dot float32
		for j, x := range row {
			dot += float32(x) * q[j]
		}
		dot *= s.scales[i]
		if len(top) == k && dot <= top[k-1].score {
			continue
		}
		pos, _ := slices.BinarySearchFunc(top, dot, func(e scored, t float32) int {
			if e.score > t {
				return -1
			}
			return 1
		})
		top = slices.Insert(top, pos, scored{h, dot})
		if len(top) > k {
			top = top[:k]
		}
	}
	return top
}
