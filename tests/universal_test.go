package tests

import (
	"bytes"
	"encoding/base64"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"runtime/debug"
	"runtime/pprof"
	"runtime/trace"
	"strings"
	"sync"
	"testing"
	"time"
	"unsafe"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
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

func expectedRegisterPressure(a []int64, iterations int64) int64 {
	primes := [28]uint64{
		3, 5, 7, 11, 13, 17, 19, 23,
		29, 31, 37, 41, 43, 47, 53, 59,
		61, 67, 71, 73, 79, 83, 89, 97,
		101, 103, 107, 109,
	}
	var v [28]uint64
	for i := range v {
		v[i] = uint64(a[i])
	}
	for i := range iterations {
		u := uint64(i)
		for j := range 27 {
			v[j] = v[j]*primes[j] + (v[j+1] ^ u)
		}
		v[27] = v[27]*primes[27] + (v[0] ^ u)
	}
	var sum uint64
	for _, x := range v {
		sum += x
	}
	return int64(sum)
}

func isCgoBuild() bool {
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return false
	}
	for _, s := range info.Settings {
		if s.Key == "CGO_ENABLED" {
			return s.Value == "1"
		}
	}
	return false
}

func stressRegisterPressureUnderSignals(t *testing.T, input []int64) {
	t.Helper()
	if prev := runtime.GOMAXPROCS(0); prev < 2 {
		runtime.GOMAXPROCS(2)
		defer runtime.GOMAXPROCS(prev)
	}

	var profBuf bytes.Buffer
	require.NoError(t, pprof.StartCPUProfile(&profBuf))

	stopGC := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-stopGC:
				return
			default:
				runtime.GC()
				time.Sleep(time.Millisecond)
			}
		}
	}()
	defer func() {
		close(stopGC)
		wg.Wait()
		pprof.StopCPUProfile()
	}()

	const stressIterations = 100_000
	expected := expectedRegisterPressure(input, stressIterations)
	deadline := time.Now().Add(200 * time.Millisecond)
	for calls := 0; calls < 10 || time.Now().Before(deadline); calls++ {
		if got := register_pressure(unsafe.Pointer(&input[0]), stressIterations); got != expected {
			t.Fatalf("register_pressure corrupted under signal delivery on call %d: got %d, want %d", calls, got, expected)
		}
	}
}

func TestArm64PreservesGRegister(t *testing.T) {
	input := make([]int64, 28)
	for i := range input {
		input[i] = int64(i + 1)
	}
	assert.Equal(t, expectedRegisterPressure(input, 0), register_pressure(unsafe.Pointer(&input[0]), 0))
	assert.Equal(t, expectedRegisterPressure(input, 10), register_pressure(unsafe.Pointer(&input[0]), 10))
	if runtime.GOARCH != "arm64" {
		return
	}

	// Deliver asynchronous SIGPROF (CPU profiler) and SIGURG (GC preemption)
	// signals while register_pressure is executing under high register pressure.
	stressRegisterPressureUnderSignals(t, input)
	if os.Getenv("GOAT_TEST_NOCGO") == "1" {
		return
	}

	// On linux/arm64, default CGO_ENABLED=1 builds link runtime/cgo and reload g
	// from TLS in sigtramp. Re-run with CGO_ENABLED=0 so runtime.sigtramp skips
	// load_g and directly dereferences R28 (g) on asynchronous signals.
	if runtime.GOOS == "linux" && isCgoBuild() {
		cmd := exec.Command("go", "test", "-v", "-run", "^TestArm64PreservesGRegister$", ".")
		cmd.Env = append(os.Environ(), "CGO_ENABLED=0", "GOAT_TEST_NOCGO=1")
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, "CGO_ENABLED=0 subtest failed:\n%s", string(out))
	}

	asm, err := os.ReadFile("o3.s")
	require.NoError(t, err)
	text := string(asm)
	start := strings.Index(text, "TEXT ·register_pressure(")
	require.NotEqual(t, -1, start)
	fnAsm := text[start:]
	if next := strings.Index(fnAsm[1:], "\nTEXT "); next != -1 {
		fnAsm = fnAsm[:next+1]
	}
	gReg := regexp.MustCompile(`\b[xwR]28\b`)
	assert.False(t, gReg.MatchString(fnAsm), "arm64 generated assembly must not use x28/w28/R28 (Go's g register)")
}
