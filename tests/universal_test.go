package tests

import (
	"bytes"
	"compress/gzip"
	"encoding/base64"
	"encoding/binary"
	"io"
	"runtime"
	"runtime/pprof"
	"runtime/trace"
	"strings"
	"testing"
	"unsafe"

	"github.com/stretchr/testify/assert"
)

func TestAdd(t *testing.T) {
	a := int64(1)
	b := int64(2)
	c := add(a, b)
	assert.Equal(t, a+b, c)
}

func TestLoadConstantPool(t *testing.T) {
	output := make([]int64, 4)
	load_constant_pool(unsafe.Pointer(&output[0]))
	assert.Equal(t, []int64{3, 4, 5, 6}, output)
}

func TestLoadZeroConstantPool(t *testing.T) {
	output := make([]int64, 3)
	load_zero_constant_pool(unsafe.Pointer(&output[0]))
	assert.Equal(t, []int64{0, 15, 16}, output)
}

func TestL2(t *testing.T) {
	a := []float32{1, 2, 3, 4}
	b := []float32{5, 6, 7, 8}
	c := l2(unsafe.Pointer(&a[0]), unsafe.Pointer(&b[0]), int64(len(a)))
	assert.Equal(t, float32(64), c)
}

func TestSquaredEuclideanDistanceFP32(t *testing.T) {
	a := []float32{1, 2, 3, 4}
	b := []float32{5, 6, 7, 8}
	result := squared_euclidean_distance_fp32(unsafe.Pointer(&a[0]), unsafe.Pointer(&b[0]), int64(len(a)))
	assert.Equal(t, float32(64), result)
}

func TestIndirectJump(t *testing.T) {
	if runtime.GOARCH == "s390x" {
		t.Skip("GoAT's s390x backend does not support Clang conditional returns")
	}
	lhs := []float32{1, 2, 3, 4, 5, 6, 7}
	rhs := []float32{2, 3, 4, 5, 6, 7, 8}
	for _, test := range []struct {
		size     int64
		expected float32
	}{
		{size: 0, expected: 0},
		{size: 1, expected: 2},
		{size: 2, expected: 8},
		{size: 3, expected: 20},
		{size: 4, expected: 40},
		{size: 5, expected: 70},
		{size: 6, expected: 112},
		{size: 7, expected: 168},
		{size: 8, expected: 0},
	} {
		result := indirect_jump(unsafe.Pointer(&lhs[0]), unsafe.Pointer(&rhs[0]), test.size)
		assert.Equal(t, test.expected, result, "size %d", test.size)
	}
}

func TestMatMul(t *testing.T) {
	a := []float32{1, 2, 3, 4}
	b := []float32{5, 6, 7, 8}
	res := make([]float32, 4)
	mat_mul(unsafe.Pointer(&a[0]), unsafe.Pointer(&b[0]), unsafe.Pointer(&res[0]), 2, 2, 2)
	assert.Equal(t, []float32{19, 22, 43, 50}, res)
}

func TestMul2(t *testing.T) {
	assert.Equal(t, float32(4), mul2(2))
}

func TestNot(t *testing.T) {
	assert.False(t, _not(true))
}

func TestLoadBool(t *testing.T) {
	value := true
	assert.True(t, load_bool(unsafe.Pointer(&value)))
}

func TestSum(t *testing.T) {
	assert.Equal(t, int64(55), sum(1, 2, 3, 4, 5, 6, 7, 8, 9, 10))
}

func TestMul(t *testing.T) {
	assert.Equal(t, float64(40320), mul(1, 2, 3, 4, 5, 6, 7, 8))
}

func TestReverse(t *testing.T) {
	a := []float32{1, 2, 3, 4, 5, 6, 7, 8, 9, 10}
	reverse(unsafe.Pointer(&a[0]), unsafe.Pointer(&a[1]), unsafe.Pointer(&a[2]), unsafe.Pointer(&a[3]), unsafe.Pointer(&a[4]),
		unsafe.Pointer(&a[5]), unsafe.Pointer(&a[6]), unsafe.Pointer(&a[7]), unsafe.Pointer(&a[8]), unsafe.Pointer(&a[9]))
	assert.Equal(t, []float32{10, 9, 8, 7, 6, 5, 4, 3, 2, 1}, a)
}

func TestBase64Encode(t *testing.T) {
	ptr := func(b []byte) unsafe.Pointer {
		if len(b) == 0 {
			return nil
		}
		return unsafe.Pointer(&b[0])
	}

	for _, input := range [][]byte{
		{},
		[]byte("f"),
		[]byte("fo"),
		[]byte("foo"),
		[]byte("hello, goat"),
	} {
		dst := make([]byte, base64.StdEncoding.EncodedLen(len(input)))
		n := base64_encode(ptr(input), int64(len(input)), ptr(dst))
		assert.Equal(t, int64(len(dst)), n)
		assert.Equal(t, base64.StdEncoding.EncodeToString(input), string(dst))
	}
}

func TestFlightRecorder(t *testing.T) {
	fr := trace.NewFlightRecorder(trace.FlightRecorderConfig{})
	assert.NoError(t, fr.Start())
	defer fr.Stop()
	assert.Equal(t, int64(3), add(1, 2))
	runtime.GC()
}

func parsePprofSampleStacks(t *testing.T, data []byte) [][]string {
	t.Helper()
	gz, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		t.Fatalf("gzip reader: %v", err)
	}
	raw, err := io.ReadAll(gz)
	if err != nil {
		t.Fatalf("gzip read: %v", err)
	}
	_ = gz.Close()

	var (
		stringTable []string
		funcNames   = make(map[uint64]int64)
		locFuncs    = make(map[uint64]uint64)
		samples     [][]uint64
	)
	readFields := func(b []byte, fn func(num, wt, val uint64, chunk []byte)) {
		for len(b) > 0 {
			tag, n := binary.Uvarint(b)
			if n <= 0 {
				t.Fatalf("bad protobuf tag")
			}
			b = b[n:]
			num, wt := tag>>3, tag&7
			switch wt {
			case 0:
				v, m := binary.Uvarint(b)
				b = b[m:]
				fn(num, wt, v, nil)
			case 1:
				b = b[8:]
			case 2:
				l, m := binary.Uvarint(b)
				b = b[m:]
				chunk := b[:l]
				b = b[l:]
				fn(num, wt, 0, chunk)
			case 5:
				b = b[4:]
			default:
				t.Fatalf("unsupported wire type %d", wt)
			}
		}
	}
	readFields(raw, func(num, _, _ uint64, chunk []byte) {
		switch num {
		case 2:
			var locs []uint64
			readFields(chunk, func(snum, swt, sval uint64, schunk []byte) {
				if snum == 1 {
					if swt == 0 {
						locs = append(locs, sval)
					} else if swt == 2 {
						for len(schunk) > 0 {
							v, m := binary.Uvarint(schunk)
							schunk = schunk[m:]
							locs = append(locs, v)
						}
					}
				}
			})
			samples = append(samples, locs)
		case 4:
			var id, fnID uint64
			readFields(chunk, func(lnum, _, lval uint64, lchunk []byte) {
				if lnum == 1 {
					id = lval
				} else if lnum == 4 {
					readFields(lchunk, func(linum, _, lival uint64, _ []byte) {
						if linum == 1 && fnID == 0 {
							fnID = lival
						}
					})
				}
			})
			locFuncs[id] = fnID
		case 5:
			var id uint64
			var nameIdx int64
			readFields(chunk, func(fnum, _, fval uint64, _ []byte) {
				if fnum == 1 {
					id = fval
				} else if fnum == 2 {
					nameIdx = int64(fval)
				}
			})
			funcNames[id] = nameIdx
		case 6:
			stringTable = append(stringTable, string(chunk))
		}
	})

	stacks := make([][]string, 0, len(samples))
	for _, locs := range samples {
		stack := make([]string, 0, len(locs))
		for _, loc := range locs {
			idx := funcNames[locFuncs[loc]]
			if idx >= 0 && int(idx) < len(stringTable) {
				stack = append(stack, stringTable[idx])
			}
		}
		stacks = append(stacks, stack)
	}
	return stacks
}

func TestArm64ProfileUnwind(t *testing.T) {
	if runtime.GOARCH != "arm64" {
		t.Skip("arm64-specific saved LR/FP unwinding test")
	}
	var buf bytes.Buffer
	assert.NoError(t, pprof.StartCPUProfile(&buf))
	var total int64
	for range 40 {
		total += spin_stack(1, 2, 3, 4, 5, 6, 7, 8, 0xdeadbeef, 5000000)
	}
	pprof.StopCPUProfile()
	assert.NotZero(t, total)

	stacks := parsePprofSampleStacks(t, buf.Bytes())
	var spinSamples, unwoundSamples int
	for _, stack := range stacks {
		if len(stack) > 0 && strings.HasSuffix(stack[0], ".spin_stack") {
			spinSamples++
			if len(stack) >= 2 && strings.Contains(stack[1], "TestArm64ProfileUnwind") {
				unwoundSamples++
			}
		}
	}
	assert.NotZero(t, spinSamples, "expected CPU profile samples inside spin_stack")
	assert.NotZero(t, unwoundSamples, "CPU profile samples in spin_stack were truncated (missing caller TestArm64ProfileUnwind)")
}
