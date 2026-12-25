package emitc

import (
	"bytes"
	"strings"
)

func (e *emitter) emitRuntimeHelpers(out *bytes.Buffer) {
	if e.needFixed || e.needSigned || e.needUnsign {
		e.needU128 = true
	}
	if e.needFixed || e.needTime {
		e.needSigned = true
	}
	if e.needStrOps || e.needStrTrim {
		e.needUTF8 = true
	}

	repl := strings.NewReplacer(
		"@ST@", e.statusEnumName(),
		"@OK@", e.statusConst("OK"),
		"@E_OVF@", e.statusConst("ERR_OVERFLOW"),
		"@E_DIV@", e.statusConst("ERR_DIV_BY_ZERO"),
		"@E_SHF@", e.statusConst("ERR_SHIFT_RANGE"),
		"@E_FLT@", e.statusConst("ERR_FLOAT_POLICY"),
		"@E_UTF8@", e.statusConst("ERR_INVALID_UTF8"),
		"@STR@", e.strTypeName(),
		"@BYTES@", e.bytesTypeName(),
	)
	write := func(s string) {
		out.WriteString(repl.Replace(s))
		out.WriteByte('\n')
	}

	if e.needU128 {
		write(`typedef struct f5_u128 {
    uint64_t hi;
    uint64_t lo;
} f5_u128;

static inline f5_u128 f5_mul64(uint64_t a, uint64_t b) {
    uint64_t a0 = a & UINT64_C(0xffffffff);
    uint64_t a1 = a >> 32;
    uint64_t b0 = b & UINT64_C(0xffffffff);
    uint64_t b1 = b >> 32;
    uint64_t p00 = a0 * b0;
    uint64_t p01 = a0 * b1;
    uint64_t p10 = a1 * b0;
    uint64_t p11 = a1 * b1;
    uint64_t mid = (p00 >> 32) + (p01 & UINT64_C(0xffffffff)) + (p10 & UINT64_C(0xffffffff));
    f5_u128 r;
    r.lo = (p00 & UINT64_C(0xffffffff)) | (mid << 32);
    r.hi = p11 + (p01 >> 32) + (p10 >> 32) + (mid >> 32);
    return r;
}

static inline f5_u128 f5_divrem_u128_u64(f5_u128 n, uint64_t d, uint64_t *rem_out) {
    f5_u128 q;
    q.hi = n.hi / d;
    uint64_t r = n.hi % d;
    uint64_t qlo = 0;
    int i;
    for (i = 63; i >= 0; i--) {
        uint64_t carry = r >> 63;
        r = (r << 1) | ((n.lo >> i) & UINT64_C(1));
        if (carry || r >= d) {
            r -= d;
            qlo |= (UINT64_C(1) << i);
        }
    }
    q.lo = qlo;
    if (rem_out != NULL) {
        *rem_out = r;
    }
    return q;
}
`)
	}

	if e.needSigned {
		// pol: 0 = checked, 1 = saturating, 2 = exact
		write(`static inline uint64_t f5_abs_i64_u(int64_t x) {
    if (x < 0) {
        return (uint64_t)(-(x + 1)) + UINT64_C(1);
    }
    return (uint64_t)x;
}

static inline @ST@ f5_fit_signed_u64(bool neg, uint64_t mag, int64_t minv, int64_t maxv, int pol, int64_t *out) {
    uint64_t min_mag = (minv < 0) ? ((uint64_t)(-(minv + 1)) + UINT64_C(1)) : UINT64_C(0);
    uint64_t max_mag = (maxv > 0) ? (uint64_t)maxv : UINT64_C(0);
    if (neg && mag > 0) {
        if (minv >= 0 || mag > min_mag) {
            if (pol == 1) { *out = minv; return @OK@; }
            return @E_OVF@;
        }
        if (mag == min_mag) {
            *out = minv;
        } else {
            *out = -(int64_t)mag;
        }
        return @OK@;
    }
    if (minv > 0 && mag < (uint64_t)minv) {
        if (pol == 1) { *out = minv; return @OK@; }
        return @E_OVF@;
    }
    if (maxv < 0 || mag > max_mag) {
        if (pol == 1) { *out = maxv; return @OK@; }
        return @E_OVF@;
    }
    *out = (int64_t)mag;
    return @OK@;
}

static inline @ST@ f5_clamp_i64(int64_t v, int64_t minv, int64_t maxv, int pol, int64_t *out) {
    if (v < minv) {
        if (pol == 1) { *out = minv; return @OK@; }
        return @E_OVF@;
    }
    if (v > maxv) {
        if (pol == 1) { *out = maxv; return @OK@; }
        return @E_OVF@;
    }
    *out = v;
    return @OK@;
}

static inline @ST@ f5_add_s(int64_t a, int64_t b, int64_t minv, int64_t maxv, int pol, int64_t *out) {
    if (b > 0 && a > INT64_MAX - b) {
        if (pol == 1) { *out = maxv; return @OK@; }
        return @E_OVF@;
    }
    if (b < 0 && a < INT64_MIN - b) {
        if (pol == 1) { *out = minv; return @OK@; }
        return @E_OVF@;
    }
    return f5_clamp_i64(a + b, minv, maxv, pol, out);
}

static inline @ST@ f5_sub_s(int64_t a, int64_t b, int64_t minv, int64_t maxv, int pol, int64_t *out) {
    if (b < 0 && a > INT64_MAX + b) {
        if (pol == 1) { *out = maxv; return @OK@; }
        return @E_OVF@;
    }
    if (b > 0 && a < INT64_MIN + b) {
        if (pol == 1) { *out = minv; return @OK@; }
        return @E_OVF@;
    }
    return f5_clamp_i64(a - b, minv, maxv, pol, out);
}

static inline @ST@ f5_mul_s(int64_t a, int64_t b, int64_t minv, int64_t maxv, int pol, int64_t *out) {
    bool neg = (a < 0) != (b < 0);
    f5_u128 p = f5_mul64(f5_abs_i64_u(a), f5_abs_i64_u(b));
    if (p.hi != 0) {
        if (pol == 1) { *out = neg ? minv : maxv; return @OK@; }
        return @E_OVF@;
    }
    return f5_fit_signed_u64(neg, p.lo, minv, maxv, pol, out);
}

static inline @ST@ f5_div_s(int64_t a, int64_t b, int64_t minv, int64_t maxv, int pol, int64_t *out) {
    if (b == 0) { return @E_DIV@; }
    if (a == INT64_MIN && b == -1) {
        return f5_fit_signed_u64(false, (uint64_t)INT64_MAX + UINT64_C(1), minv, maxv, pol, out);
    }
    if (pol == 2 && (a % b) != 0) { return @E_OVF@; }
    return f5_clamp_i64(a / b, minv, maxv, pol, out);
}

static inline @ST@ f5_mod_s(int64_t a, int64_t b, int64_t minv, int64_t maxv, int pol, int64_t *out) {
    if (b == 0) { return @E_DIV@; }
    if (a == INT64_MIN && b == -1) { *out = 0; return @OK@; }
    return f5_clamp_i64(a % b, minv, maxv, pol, out);
}

static inline @ST@ f5_neg_s(int64_t a, int64_t minv, int64_t maxv, int pol, int64_t *out) {
    if (a == 0) { return f5_clamp_i64(0, minv, maxv, pol, out); }
    return f5_fit_signed_u64(a > 0, f5_abs_i64_u(a), minv, maxv, pol, out);
}

static inline @ST@ f5_abs_s(int64_t a, int64_t minv, int64_t maxv, int pol, int64_t *out) {
    return f5_fit_signed_u64(false, f5_abs_i64_u(a), minv, maxv, pol, out);
}
`)
	}

	if e.needUnsign {
		write(`static inline @ST@ f5_clamp_u64(uint64_t v, uint64_t maxv, int pol, uint64_t *out) {
    if (v > maxv) {
        if (pol == 1) { *out = maxv; return @OK@; }
        return @E_OVF@;
    }
    *out = v;
    return @OK@;
}

static inline @ST@ f5_add_u(uint64_t a, uint64_t b, uint64_t maxv, int pol, uint64_t *out) {
    if (b > maxv || a > maxv - b) {
        if (pol == 1) { *out = maxv; return @OK@; }
        return @E_OVF@;
    }
    *out = a + b;
    return @OK@;
}

static inline @ST@ f5_sub_u(uint64_t a, uint64_t b, uint64_t maxv, int pol, uint64_t *out) {
    if (a < b) {
        if (pol == 1) { *out = 0; return @OK@; }
        return @E_OVF@;
    }
    return f5_clamp_u64(a - b, maxv, pol, out);
}

static inline @ST@ f5_mul_u(uint64_t a, uint64_t b, uint64_t maxv, int pol, uint64_t *out) {
    f5_u128 p = f5_mul64(a, b);
    if (p.hi != 0 || p.lo > maxv) {
        if (pol == 1) { *out = maxv; return @OK@; }
        return @E_OVF@;
    }
    *out = p.lo;
    return @OK@;
}

static inline @ST@ f5_div_u(uint64_t a, uint64_t b, uint64_t maxv, int pol, uint64_t *out) {
    if (b == 0) { return @E_DIV@; }
    if (pol == 2 && (a % b) != 0) { return @E_OVF@; }
    return f5_clamp_u64(a / b, maxv, pol, out);
}

static inline @ST@ f5_mod_u(uint64_t a, uint64_t b, uint64_t maxv, int pol, uint64_t *out) {
    if (b == 0) { return @E_DIV@; }
    return f5_clamp_u64(a % b, maxv, pol, out);
}
`)
	}

	if e.needShift {
		write(`static inline @ST@ f5_shl_u(uint64_t a, uint64_t s, unsigned bits, uint64_t mask, uint64_t *out) {
    if (s >= (uint64_t)bits) { return @E_SHF@; }
    *out = (a << s) & mask;
    return @OK@;
}

static inline @ST@ f5_shr_u(uint64_t a, uint64_t s, unsigned bits, uint64_t *out) {
    if (s >= (uint64_t)bits) { return @E_SHF@; }
    *out = a >> s;
    return @OK@;
}

static inline int64_t f5_sign_extend(uint64_t u, unsigned bits) {
    if (bits == 64) {
        int64_t r;
        memcpy(&r, &u, sizeof(r));
        return r;
    }
    uint64_t sign_bit = UINT64_C(1) << (bits - 1);
    uint64_t mask = (UINT64_C(1) << bits) - UINT64_C(1);
    u &= mask;
    if ((u & sign_bit) != 0) {
        u |= ~mask;
    }
    {
        int64_t r;
        memcpy(&r, &u, sizeof(r));
        return r;
    }
}

static inline @ST@ f5_shl_s(int64_t a, uint64_t s, unsigned bits, int64_t *out) {
    uint64_t u;
    if (s >= (uint64_t)bits) { return @E_SHF@; }
    memcpy(&u, &a, sizeof(u));
    *out = f5_sign_extend(u << s, bits);
    return @OK@;
}

static inline @ST@ f5_shr_s(int64_t a, uint64_t s, unsigned bits, int64_t *out) {
    if (s >= (uint64_t)bits) { return @E_SHF@; }
    if (s == 0) { *out = a; return @OK@; }
    if (a < 0) {
        uint64_t u;
        memcpy(&u, &a, sizeof(u));
        u = ~((~u) >> s);
        memcpy(out, &u, sizeof(u));
    } else {
        *out = (int64_t)(((uint64_t)a) >> s);
    }
    return @OK@;
}
`)
		e.needStringH = true
	}

	if e.needFixed {
		// rmode: 0=half_even, 1=half_up, 2=trunc, 3=floor, 4=ceil
		write(`static const uint64_t f5_pow10[19] = {
    UINT64_C(1),
    UINT64_C(10),
    UINT64_C(100),
    UINT64_C(1000),
    UINT64_C(10000),
    UINT64_C(100000),
    UINT64_C(1000000),
    UINT64_C(10000000),
    UINT64_C(100000000),
    UINT64_C(1000000000),
    UINT64_C(10000000000),
    UINT64_C(100000000000),
    UINT64_C(1000000000000),
    UINT64_C(10000000000000),
    UINT64_C(100000000000000),
    UINT64_C(1000000000000000),
    UINT64_C(10000000000000000),
    UINT64_C(100000000000000000),
    UINT64_C(1000000000000000000)
};

static inline @ST@ f5_fixed_divround(bool neg, f5_u128 num, uint64_t den, int rmode, int64_t minv, int64_t maxv, int pol, int64_t *out) {
    uint64_t rem = 0;
    f5_u128 q = f5_divrem_u128_u64(num, den, &rem);
    if (rem != 0) {
        bool inc = false;
        if (pol == 2) { return @E_OVF@; }
        if (rmode == 0 || rmode == 1) {
            uint64_t rhi = rem >> 63;
            uint64_t rlo = rem << 1;
            int cmp = rhi ? 1 : ((rlo > den) ? 1 : ((rlo < den) ? -1 : 0));
            if (rmode == 1) {
                inc = (cmp >= 0);
            } else {
                inc = (cmp > 0) || (cmp == 0 && (q.lo & UINT64_C(1)) != 0);
            }
        } else if (rmode == 3) {
            inc = neg;
        } else if (rmode == 4) {
            inc = !neg;
        }
        if (inc) {
            q.lo++;
            if (q.lo == 0) { q.hi++; }
        }
    }
    if (q.hi == 0 && q.lo == 0) { neg = false; }
    if (q.hi != 0) {
        if (pol == 1) { *out = neg ? minv : maxv; return @OK@; }
        return @E_OVF@;
    }
    return f5_fit_signed_u64(neg, q.lo, minv, maxv, pol, out);
}

static inline @ST@ f5_fixed_mul(int64_t a, int64_t b, uint8_t scale, int rmode, int64_t minv, int64_t maxv, int pol, int64_t *out) {
    bool neg = (a < 0) != (b < 0);
    f5_u128 prod = f5_mul64(f5_abs_i64_u(a), f5_abs_i64_u(b));
    return f5_fixed_divround(neg, prod, f5_pow10[scale], rmode, minv, maxv, pol, out);
}

static inline @ST@ f5_fixed_div(int64_t a, int64_t b, uint8_t scale, int rmode, int64_t minv, int64_t maxv, int pol, int64_t *out) {
    bool neg;
    f5_u128 num;
    if (b == 0) { return @E_DIV@; }
    neg = (a < 0) != (b < 0);
    num = f5_mul64(f5_abs_i64_u(a), f5_pow10[scale]);
    return f5_fixed_divround(neg, num, f5_abs_i64_u(b), rmode, minv, maxv, pol, out);
}
`)
	}

	if e.needFloat {
		// nan_pol: 0=reject, 1=canonical, 2=allow; inf_pol: 0=reject, 1=allow
		write(`static inline uint64_t f5_f64_bits(double d) {
    uint64_t u;
    memcpy(&u, &d, sizeof(u));
    return u;
}

static inline double f5_f64_from_bits(uint64_t u) {
    double d;
    memcpy(&d, &u, sizeof(d));
    return d;
}

static inline bool f5_f64_isnan(double d) {
    uint64_t u = f5_f64_bits(d);
    return ((u & UINT64_C(0x7ff0000000000000)) == UINT64_C(0x7ff0000000000000)) &&
           ((u & UINT64_C(0x000fffffffffffff)) != 0);
}

static inline bool f5_f64_isinf(double d) {
    uint64_t u = f5_f64_bits(d);
    return (u & UINT64_C(0x7fffffffffffffff)) == UINT64_C(0x7ff0000000000000);
}

static inline double f5_f64_abs(double d) {
    return f5_f64_from_bits(f5_f64_bits(d) & UINT64_C(0x7fffffffffffffff));
}

static inline @ST@ f5_f64_check(double d, int nan_pol, int inf_pol, double *out) {
    if (f5_f64_isnan(d)) {
        if (nan_pol == 1) {
            *out = f5_f64_from_bits(UINT64_C(0x7ff8000000000000));
            return @OK@;
        }
        if (nan_pol == 2) {
            *out = d;
            return @OK@;
        }
        return @E_FLT@;
    }
    if (f5_f64_isinf(d)) {
        if (inf_pol == 1) {
            *out = d;
            return @OK@;
        }
        return @E_FLT@;
    }
    *out = d;
    return @OK@;
}

static inline @ST@ f5_f64_div(double a, double b, int nan_pol, int inf_pol, double *out) {
    if (b == 0.0) {
        if (inf_pol == 0 || (a == 0.0 && nan_pol == 0)) {
            return @E_DIV@;
        }
    }
    return f5_f64_check(a / b, nan_pol, inf_pol, out);
}

static inline @ST@ f5_f64_cmp(double a, double b, int nan_a, int nan_b, int *out) {
    bool an = f5_f64_isnan(a);
    bool bn = f5_f64_isnan(b);
    if (an || bn) {
        if (nan_a == 0 || nan_b == 0) { return @E_FLT@; }
        if (an && bn) { *out = 0; return @OK@; }
        *out = an ? 1 : -1;
        return @OK@;
    }
    if (a == b) { *out = 0; return @OK@; }
    *out = (a < b) ? -1 : 1;
    return @OK@;
}
`)
		e.needStringH = true
	}

	if e.needUTF8 {
		write(`static inline size_t f5_utf8_decode(const unsigned char *s, size_t len, uint32_t *cp) {
    unsigned char c0;
    if (len == 0) { return 0; }
    c0 = s[0];
    if (c0 < 0x80) {
        *cp = c0;
        return 1;
    }
    if (c0 >= 0xC2 && c0 <= 0xDF) {
        if (len < 2 || (s[1] & 0xC0) != 0x80) { return 0; }
        *cp = ((uint32_t)(c0 & 0x1F) << 6) | (uint32_t)(s[1] & 0x3F);
        return 2;
    }
    if (c0 >= 0xE0 && c0 <= 0xEF) {
        if (len < 3 || (s[1] & 0xC0) != 0x80 || (s[2] & 0xC0) != 0x80) { return 0; }
        if (c0 == 0xE0 && s[1] < 0xA0) { return 0; }
        if (c0 == 0xED && s[1] >= 0xA0) { return 0; }
        *cp = ((uint32_t)(c0 & 0x0F) << 12) | ((uint32_t)(s[1] & 0x3F) << 6) | (uint32_t)(s[2] & 0x3F);
        return 3;
    }
    if (c0 >= 0xF0 && c0 <= 0xF4) {
        if (len < 4 || (s[1] & 0xC0) != 0x80 || (s[2] & 0xC0) != 0x80 || (s[3] & 0xC0) != 0x80) { return 0; }
        if (c0 == 0xF0 && s[1] < 0x90) { return 0; }
        if (c0 == 0xF4 && s[1] >= 0x90) { return 0; }
        *cp = ((uint32_t)(c0 & 0x07) << 18) | ((uint32_t)(s[1] & 0x3F) << 12) | ((uint32_t)(s[2] & 0x3F) << 6) | (uint32_t)(s[3] & 0x3F);
        return 4;
    }
    return 0;
}

static inline bool f5_utf8_valid(const unsigned char *s, size_t len) {
    size_t i = 0;
    uint32_t cp = 0;
    if (len > 0 && s == NULL) { return false; }
    while (i < len) {
        size_t n = f5_utf8_decode(s + i, len - i, &cp);
        if (n == 0) { return false; }
        i += n;
    }
    return true;
}
`)
	}

	if e.needStrOps || e.needStr || e.needBytes {
		write(`static inline bool f5_mem_eq(const void *a, size_t alen, const void *b, size_t blen) {
    if (alen != blen) { return false; }
    if (alen == 0) { return true; }
    return memcmp(a, b, alen) == 0;
}

static inline int f5_mem_cmp(const void *a, size_t alen, const void *b, size_t blen) {
    size_t n = (alen < blen) ? alen : blen;
    if (n > 0) {
        int c = memcmp(a, b, n);
        if (c != 0) { return (c < 0) ? -1 : 1; }
    }
    if (alen < blen) { return -1; }
    if (alen > blen) { return 1; }
    return 0;
}
`)
		e.needStringH = true
	}

	if e.needStrOps {
		write(`static inline uint64_t f5_utf8_scalar_len(const char *data, size_t len) {
    size_t i = 0;
    uint64_t count = 0;
    uint32_t cp = 0;
    while (i < len) {
        size_t n = f5_utf8_decode((const unsigned char *)data + i, len - i, &cp);
        if (n == 0) { n = 1; }
        i += n;
        count++;
    }
    return count;
}

static inline bool f5_utf8_scalar_at(const char *data, size_t len, uint64_t idx, uint32_t *out) {
    size_t i = 0;
    uint64_t cur = 0;
    uint32_t cp = 0;
    while (i < len) {
        size_t n = f5_utf8_decode((const unsigned char *)data + i, len - i, &cp);
        if (n == 0) { return false; }
        if (cur == idx) { *out = cp; return true; }
        i += n;
        cur++;
    }
    return false;
}

static inline bool f5_mem_contains(const char *hay, size_t hlen, const char *needle, size_t nlen) {
    size_t i;
    if (nlen == 0) { return true; }
    if (nlen > hlen) { return false; }
    for (i = 0; i <= hlen - nlen; i++) {
        if (memcmp(hay + i, needle, nlen) == 0) { return true; }
    }
    return false;
}

static inline bool f5_mem_starts_with(const char *s, size_t slen, const char *p, size_t plen) {
    if (plen == 0) { return true; }
    if (plen > slen) { return false; }
    return memcmp(s, p, plen) == 0;
}

static inline bool f5_mem_ends_with(const char *s, size_t slen, const char *p, size_t plen) {
    if (plen == 0) { return true; }
    if (plen > slen) { return false; }
    return memcmp(s + (slen - plen), p, plen) == 0;
}
`)
	}

	if e.needStrTrim {
		write(`static inline bool f5_is_space(uint32_t r) {
    if (r <= 0x20) {
        return r == 0x09 || r == 0x0A || r == 0x0B || r == 0x0C || r == 0x0D || r == 0x20;
    }
    if (r < 0x85) { return false; }
    if (r == 0x85 || r == 0xA0 || r == 0x1680 || r == 0x2028 || r == 0x2029 || r == 0x202F || r == 0x205F || r == 0x3000) {
        return true;
    }
    return r >= 0x2000 && r <= 0x200A;
}

static inline @STR@ f5_str_trim(@STR@ s) {
    size_t start = 0;
    size_t end = s.len;
    size_t i = 0;
    uint32_t cp = 0;
    while (start < end) {
        size_t n = f5_utf8_decode((const unsigned char *)s.data + start, end - start, &cp);
        if (n == 0 || !f5_is_space(cp)) { break; }
        start += n;
    }
    i = start;
    end = start;
    while (i < s.len) {
        size_t n = f5_utf8_decode((const unsigned char *)s.data + i, s.len - i, &cp);
        if (n == 0) { end = s.len; break; }
        i += n;
        if (!f5_is_space(cp)) { end = i; }
    }
    {
        @STR@ r;
        r.data = (end > start) ? (s.data + start) : "";
        r.len = end - start;
        return r;
    }
}
`)
	}
}
