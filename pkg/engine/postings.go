package engine

import (
	"encoding/binary"
	"fmt"
	"math"
)

type posting [3][]uint32

func encodePosting(p posting) []byte {
	var data []byte
	for _, positions := range p {
		data = binary.AppendUvarint(data, uint64(len(positions)))
		var previous uint32
		for _, position := range positions {
			data = binary.AppendUvarint(data, uint64(position-previous))
			previous = position
		}
	}
	return data
}

func decodePosting(data []byte) (posting, error) {
	var p posting
	invalid := fmt.Errorf("invalid posting encoding")
	for i := range p {
		size, n := binary.Uvarint(data)
		if n <= 0 || size > uint64(len(data)-n) {
			return posting{}, invalid
		}
		data = data[n:]
		p[i] = make([]uint32, 0, size)
		var position uint64
		for range size {
			delta, n := binary.Uvarint(data)
			if n <= 0 || delta > math.MaxUint32-position || (delta == 0 && len(p[i]) > 0) {
				return posting{}, invalid
			}
			position += delta
			p[i] = append(p[i], uint32(position))
			data = data[n:]
		}
	}
	if len(data) != 0 || len(p[0])+len(p[1])+len(p[2]) == 0 {
		return posting{}, invalid
	}
	return p, nil
}

func intersect(a, b []uint64) []uint64 {
	result := make([]uint64, 0, min(len(a), len(b)))
	for i, j := 0, 0; i < len(a) && j < len(b); {
		switch {
		case a[i] < b[j]:
			i++
		case a[i] > b[j]:
			j++
		default:
			result = append(result, a[i])
			i++
			j++
		}
	}
	return result
}

func union(a, b []uint64) []uint64 {
	result := make([]uint64, 0, len(a)+len(b))
	i, j := 0, 0
	for i < len(a) && j < len(b) {
		switch {
		case a[i] < b[j]:
			result = append(result, a[i])
			i++
		case a[i] > b[j]:
			result = append(result, b[j])
			j++
		default:
			result = append(result, a[i])
			i++
			j++
		}
	}
	result = append(result, a[i:]...)
	return append(result, b[j:]...)
}

func difference(a, b []uint64) []uint64 {
	result := make([]uint64, 0, len(a))
	j := 0
	for _, id := range a {
		for j < len(b) && b[j] < id {
			j++
		}
		if j == len(b) || b[j] != id {
			result = append(result, id)
		}
	}
	return result
}
