#if defined(__aarch64__)
#include <arm_neon.h>
#elif defined(__riscv_vector)
#include <riscv_vector.h>
#elif defined(__s390x__)
#include <vecintrin.h>
#endif

__asm__(
    ".section .rodata\n"
    ".p2align 3\n"
    "section_constant:\n"
    ".quad 1\n"
    ".text\n");

long add(long a, long b)
{
    return a + b;
}

void load_constant_pool(long long *output)
{
#if defined(__powerpc64__)
    static const double values[4] __attribute__((section(".rodata.cst32"), aligned(32))) = {
#else
    static const double values[4] __attribute__((aligned(32))) = {
#endif
        3.141592653589793,
        4.141592653589793,
        5.141592653589793,
        6.141592653589793,
    };
    const volatile double *p = values;
    output[0] = (long long)p[0];
    output[1] = (long long)p[1];
    output[2] = (long long)p[2];
    output[3] = (long long)p[3];
}

void load_zero_constant_pool(long long *output)
{
#if defined(__powerpc64__)
    /* Keep each value in a separate section so GCC emits independent TOC references. */
    static const unsigned char zeros_data[8]
        __attribute__((section(".rodata.goat_zero"), aligned(8))) = {0};
    static const unsigned char fills_data[8]
        __attribute__((section(".rodata.goat_fill"), aligned(8))) = {
            15, 15, 15, 15, 15, 15, 15, 15,
        };
    static const long long marker
        __attribute__((section(".rodata.goat_value"), aligned(8))) = 16;
    const volatile unsigned char *zeros = zeros_data;
    const volatile unsigned char *fills = fills_data;
    const volatile long long *value = &marker;
#else
    static const struct __attribute__((aligned(16))) {
        unsigned char zeros[8];
        unsigned char fills[8];
        long long value;
    } values = {{0}, {15, 15, 15, 15, 15, 15, 15, 15}, 16};
    const volatile unsigned char *zeros = values.zeros;
    const volatile unsigned char *fills = values.fills;
    const volatile long long *value = &values.value;
#endif
    output[0] = zeros[0];
    output[1] = fills[0];
    output[2] = *value;
}

float l2(const float *a, const float *b, long n)
{
    float sum = 0;
    for (int i = 0; i < n; i++)
    {
        float diff = a[i] - b[i];
        float sq = diff * diff;
        sum += sq;
    }
    return sum;
}

float squared_euclidean_distance_fp32(const float *lhs, const float *rhs, long size)
{
    float result = 0;
    for (long i = 0; i < size; ++i)
    {
        float d = lhs[i] - rhs[i];
        result += d * d;
    }
    return result;
}

void mat_mul(float *a, float *b, float *res, long d1, long d2, long d3)
{
    for (int i = 0; i < d1; i++)
    {
        for (int j = 0; j < d3; j++)
        {
            float sum = 0;
            for (int k = 0; k < d2; k++)
            {
                sum += a[i * d2 + k] * b[k * d3 + j];
            }
            res[i * d3 + j] = sum;
        }
    }
}

inline __attribute__((always_inline)) float add_inline(float a, float b)
{
    return a + b;
}

float mul2(float a)
{
    return add_inline(a, a);
}

_Bool _not(_Bool a)
{
    return !a;
}

_Bool load_bool(const _Bool *value)
{
    return *value;
}

long sum(long x1, long x2, long x3, long x4, long x5, long x6, long x7, long x8, long x9, long x10)
{
    return x1 + x2 + x3 + x4 + x5 + x6 + x7 + x8 + x9 + x10;
}

double mul(float v1, double v2, float v3, float v4, double v5, double v6, long v7, double v8)
{
    return v1 * v2 * v3 * v4 * v5 * v6 * v7 * v8;
}

void reverse(float *x1, float *x2, float *x3, float *x4, float *x5, float *x6, float *x7, float *x8, float *x9, float *x10)
{
    float tmp;
    tmp = *x1; *x1 = *x10; *x10 = tmp;
    tmp = *x2; *x2 = *x9; *x9 = tmp;
    tmp = *x3; *x3 = *x8; *x8 = tmp;
    tmp = *x4; *x4 = *x7; *x7 = tmp;
    tmp = *x5; *x5 = *x6; *x6 = tmp;
}

const char base64_encode_table[64] = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/";

long base64_encode(const unsigned char *src, long n, char *dst)
{
    long i = 0;
    long j = 0;

    while (i + 2 < n)
    {
        unsigned int v = ((unsigned int)src[i] << 16) |
                         ((unsigned int)src[i + 1] << 8) |
                         (unsigned int)src[i + 2];
        dst[j++] = base64_encode_table[(v >> 18) & 0x3f];
        dst[j++] = base64_encode_table[(v >> 12) & 0x3f];
        dst[j++] = base64_encode_table[(v >> 6) & 0x3f];
        dst[j++] = base64_encode_table[v & 0x3f];
        i += 3;
    }

    if (i < n)
    {
        unsigned int v = (unsigned int)src[i] << 16;
        dst[j++] = base64_encode_table[(v >> 18) & 0x3f];

        if (i + 1 < n)
        {
            v |= (unsigned int)src[i + 1] << 8;
            dst[j++] = base64_encode_table[(v >> 12) & 0x3f];
            dst[j++] = base64_encode_table[(v >> 6) & 0x3f];
            dst[j++] = '=';
        }
        else
        {
            dst[j++] = base64_encode_table[(v >> 12) & 0x3f];
            dst[j++] = '=';
            dst[j++] = '=';
        }
    }

    return j;
}

long stack_bool_long(long a1, long a2, long a3, long a4, long a5,
                     long a6, long a7, long a8, _Bool b, long c)
{
    return a1 + a2 + a3 + a4 + a5 + a6 + a7 + a8 + (b ? 100 : 0) + c;
}

float stack_float_float(float f1, float f2, float f3, float f4, float f5,
                        float f6, float f7, float f8, float f9, float f10)
{
    return f1 + f2 + f3 + f4 + f5 + f6 + f7 + f8 + f9 + f10;
}
