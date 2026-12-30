package engine

import (
	"encoding/binary"
	"errors"
	"math"
	"slices"
)

type posting [3][]uint32
type fieldFrequencies [3]uint32

var errInvalidPosting = errors.New("invalid posting encoding")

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
	return decodePostingInto(data, posting{})
}

// decodePostingInto lets phrase evaluation reuse buffers across documents.
func decodePostingInto(data []byte, p posting) (posting, error) {
	for i := range p {
		size, n := binary.Uvarint(data)
		if n <= 0 || size > uint64(len(data)-n) {
			return posting{}, errInvalidPosting
		}
		data = data[n:]
		p[i] = slices.Grow(p[i][:0], int(size))
		var position uint64
		for range size {
			delta, n := binary.Uvarint(data)
			if n <= 0 || delta > math.MaxUint32-position || (delta == 0 && len(p[i]) > 0) {
				return posting{}, errInvalidPosting
			}
			position += delta
			p[i] = append(p[i], uint32(position))
			data = data[n:]
		}
	}
	if len(data) != 0 || len(p[0])+len(p[1])+len(p[2]) == 0 {
		return posting{}, errInvalidPosting
	}
	return p, nil
}

// postingFrequencies reads the field counts from the existing posting format.
// Delta bytes are scanned for varint boundaries without reconstructing positions.
func postingFrequencies(data []byte) (fieldFrequencies, error) {
	var frequencies fieldFrequencies
	for field := range frequencies {
		count, n := binary.Uvarint(data)
		if n <= 0 || count > uint64(len(data)-n) || count > math.MaxUint32 {
			return fieldFrequencies{}, errInvalidPosting
		}
		end := n
		for range count {
			start := end
			for end < len(data) && end-start < binary.MaxVarintLen64 && data[end]&0x80 != 0 {
				end++
			}
			if end == len(data) || end-start >= binary.MaxVarintLen64 ||
				(end-start == binary.MaxVarintLen64-1 && data[end] > 1) {
				return fieldFrequencies{}, errInvalidPosting
			}
			end++
		}
		frequencies[field] = uint32(count)
		data = data[end:]
	}
	if len(data) != 0 || frequencies == (fieldFrequencies{}) {
		return fieldFrequencies{}, errInvalidPosting
	}
	return frequencies, nil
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
