float indirect_jump(const float *lhs, const float *rhs, long size)
{
    float result = 0;
    switch (size) {
    case 7:
        result += lhs[6] * rhs[6];
    case 6:
        result += lhs[5] * rhs[5];
    case 5:
        result += lhs[4] * rhs[4];
    case 4:
        result += lhs[3] * rhs[3];
    case 3:
        result += lhs[2] * rhs[2];
    case 2:
        result += lhs[1] * rhs[1];
    case 1:
        result += lhs[0] * rhs[0];
    }
    return result;
}

long register_pressure(const long *a)
{
    unsigned long v0 = a[0], v1 = a[1], v2 = a[2], v3 = a[3], v4 = a[4], v5 = a[5], v6 = a[6], v7 = a[7],
                  v8 = a[8], v9 = a[9], v10 = a[10], v11 = a[11], v12 = a[12], v13 = a[13], v14 = a[14], v15 = a[15],
                  v16 = a[16], v17 = a[17], v18 = a[18], v19 = a[19], v20 = a[20], v21 = a[21], v22 = a[22], v23 = a[23],
                  v24 = a[24], v25 = a[25], v26 = a[26], v27 = a[27];
    for (long i = 0; i < 100000; i++)
    {
        unsigned long u = (unsigned long)i;
        v0 = v0 * 3 + (v1 ^ u); v1 = v1 * 5 + (v2 ^ u); v2 = v2 * 7 + (v3 ^ u); v3 = v3 * 11 + (v4 ^ u);
        v4 = v4 * 13 + (v5 ^ u); v5 = v5 * 17 + (v6 ^ u); v6 = v6 * 19 + (v7 ^ u); v7 = v7 * 23 + (v8 ^ u);
        v8 = v8 * 29 + (v9 ^ u); v9 = v9 * 31 + (v10 ^ u); v10 = v10 * 37 + (v11 ^ u); v11 = v11 * 41 + (v12 ^ u);
        v12 = v12 * 43 + (v13 ^ u); v13 = v13 * 47 + (v14 ^ u); v14 = v14 * 53 + (v15 ^ u); v15 = v15 * 59 + (v16 ^ u);
        v16 = v16 * 61 + (v17 ^ u); v17 = v17 * 67 + (v18 ^ u); v18 = v18 * 71 + (v19 ^ u); v19 = v19 * 73 + (v20 ^ u);
        v20 = v20 * 79 + (v21 ^ u); v21 = v21 * 83 + (v22 ^ u); v22 = v22 * 89 + (v23 ^ u); v23 = v23 * 97 + (v24 ^ u);
        v24 = v24 * 101 + (v25 ^ u); v25 = v25 * 103 + (v26 ^ u); v26 = v26 * 107 + (v27 ^ u); v27 = v27 * 109 + (v0 ^ u);
    }
    return (long)(v0 + v1 + v2 + v3 + v4 + v5 + v6 + v7 + v8 + v9 + v10 + v11 + v12 + v13 +
                  v14 + v15 + v16 + v17 + v18 + v19 + v20 + v21 + v22 + v23 + v24 + v25 + v26 + v27);
}

long gcd(long a, long b)
{
    do {
        if (a > b)
            a -= b;
        else if (b > a)
            b -= a;
    } while (a != b);
    return a;
}

long early_ret_cbz(const long *p, long n)
{
    if (n == 0)
    {
        return 42;
    }
    volatile long s = 0;
    for (long i = 0; i < n; i++)
    {
        s += p[i];
    }
    return s;
}

long sum_early(long x1, long x2, long x3, long x4, long x5,
               long x6, long x7, long x8, long x9, long x10)
{
    if (x1 == 0)
    {
        return 0;
    }
    volatile long s = x1 + x2 + x3 + x4 + x5 + x6 + x7 + x8 + x9 + x10;
    for (long i = 0; i < x1; i++)
    {
        s += i;
    }
    return s;
}
