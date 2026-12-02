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
    long v0 = a[0], v1 = a[1], v2 = a[2], v3 = a[3], v4 = a[4], v5 = a[5], v6 = a[6], v7 = a[7],
         v8 = a[8], v9 = a[9], v10 = a[10], v11 = a[11], v12 = a[12], v13 = a[13], v14 = a[14], v15 = a[15],
         v16 = a[16], v17 = a[17], v18 = a[18], v19 = a[19], v20 = a[20], v21 = a[21], v22 = a[22], v23 = a[23],
         v24 = a[24], v25 = a[25], v26 = a[26], v27 = a[27];
    for (int i = 0; i < 10; i++)
    {
        v0 ^= v1 + i; v1 ^= v2 + i; v2 ^= v3 + i; v3 ^= v4 + i;
        v4 ^= v5 + i; v5 ^= v6 + i; v6 ^= v7 + i; v7 ^= v8 + i;
        v8 ^= v9 + i; v9 ^= v10 + i; v10 ^= v11 + i; v11 ^= v12 + i;
        v12 ^= v13 + i; v13 ^= v14 + i; v14 ^= v15 + i; v15 ^= v16 + i;
        v16 ^= v17 + i; v17 ^= v18 + i; v18 ^= v19 + i; v19 ^= v20 + i;
        v20 ^= v21 + i; v21 ^= v22 + i; v22 ^= v23 + i; v23 ^= v24 + i;
        v24 ^= v25 + i; v25 ^= v26 + i; v26 ^= v27 + i; v27 ^= v0 + i;
    }
    return v0 + v1 + v2 + v3 + v4 + v5 + v6 + v7 + v8 + v9 + v10 + v11 + v12 + v13 +
           v14 + v15 + v16 + v17 + v18 + v19 + v20 + v21 + v22 + v23 + v24 + v25 + v26 + v27;
}
