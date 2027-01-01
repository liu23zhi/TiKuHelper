#include "tls_http.h"
#include "tiku_config.h"
#include "ed25519_verify.h"

#include <ctype.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

#ifdef TIKU_USE_MBEDTLS
#include "tiku_ca_bundle.h"
#include <psa/crypto.h>
#include <mbedtls/ctr_drbg.h>
#include <mbedtls/entropy.h>
#include <mbedtls/error.h>
#include <mbedtls/net_sockets.h>
#include <mbedtls/pk.h>
#include <mbedtls/ssl.h>
#include <mbedtls/x509_crt.h>
#endif

#ifdef _WIN32
#define WIN32_LEAN_AND_MEAN
#include <winsock2.h>
#include <ws2tcpip.h>
#include <windows.h>
#endif

/* ---- Portable SHA-256 (FIPS 180-4) ---- */
static const uint32_t sha256_k[64] = {
    0x428a2f98U, 0x71374491U, 0xb5c0fbcfU, 0xe9b5dba5U, 0x3956c25bU, 0x59f111f1U, 0x923f82a4U, 0xab1c5ed5U,
    0xd807aa98U, 0x12835b01U, 0x243185beU, 0x550c7dc3U, 0x72be5d74U, 0x80deb1feU, 0x9bdc06a7U, 0xc19bf174U,
    0xe49b69c1U, 0xefbe4786U, 0x0fc19dc6U, 0x240ca1ccU, 0x2de92c6fU, 0x4a7484aaU, 0x5cb0a9dcU, 0x76f988daU,
    0x983e5152U, 0xa831c66dU, 0xb00327c8U, 0xbf597fc7U, 0xc6e00bf3U, 0xd5a79147U, 0x06ca6351U, 0x14292967U,
    0x27b70a85U, 0x2e1b2138U, 0x4d2c6dfcU, 0x53380d13U, 0x650a7354U, 0x766a0abbU, 0x81c2c92eU, 0x92722c85U,
    0xa2bfe8a1U, 0xa81a664bU, 0xc24b8b70U, 0xc76c51a3U, 0xd192e819U, 0xd6990624U, 0xf40e3585U, 0x106aa070U,
    0x19a4c116U, 0x1e376c08U, 0x2748774cU, 0x34b0bcb5U, 0x391c0cb3U, 0x4ed8aa4aU, 0x5b9cca4fU, 0x682e6ff3U,
    0x748f82eeU, 0x78a5636fU, 0x84c87814U, 0x8cc70208U, 0x90befffaU, 0xa4506cebU, 0xbef9a3f7U, 0xc67178f2U
};

static uint32_t ror32(uint32_t x, int n) { return (x >> n) | (x << (32 - n)); }

static void sha256_transform(tiku_sha256_ctx_t *ctx, const uint8_t block[64]) {
    uint32_t w[64], a, b, c, d, e, f, g, h;
    int i;
    for (i = 0; i < 16; i++) {
        w[i] = ((uint32_t)block[i * 4] << 24) | ((uint32_t)block[i * 4 + 1] << 16) |
               ((uint32_t)block[i * 4 + 2] << 8) | (uint32_t)block[i * 4 + 3];
    }
    for (i = 16; i < 64; i++) {
        uint32_t s0 = ror32(w[i - 15], 7) ^ ror32(w[i - 15], 18) ^ (w[i - 15] >> 3);
        uint32_t s1 = ror32(w[i - 2], 17) ^ ror32(w[i - 2], 19) ^ (w[i - 2] >> 10);
        w[i] = w[i - 16] + s0 + w[i - 7] + s1;
    }
    a = ctx->state[0]; b = ctx->state[1]; c = ctx->state[2]; d = ctx->state[3];
    e = ctx->state[4]; f = ctx->state[5]; g = ctx->state[6]; h = ctx->state[7];
    for (i = 0; i < 64; i++) {
        uint32_t S1 = ror32(e, 6) ^ ror32(e, 11) ^ ror32(e, 25);
        uint32_t ch = (e & f) ^ ((~e) & g);
        uint32_t t1 = h + S1 + ch + sha256_k[i] + w[i];
        uint32_t S0 = ror32(a, 2) ^ ror32(a, 13) ^ ror32(a, 22);
        uint32_t maj = (a & b) ^ (a & c) ^ (b & c);
        uint32_t t2 = S0 + maj;
        h = g; g = f; f = e; e = d + t1;
        d = c; c = b; b = a; a = t1 + t2;
    }
    ctx->state[0] += a; ctx->state[1] += b; ctx->state[2] += c; ctx->state[3] += d;
    ctx->state[4] += e; ctx->state[5] += f; ctx->state[6] += g; ctx->state[7] += h;
}

void tiku_sha256_init(tiku_sha256_ctx_t *ctx) {
    ctx->state[0] = 0x6a09e667U; ctx->state[1] = 0xbb67ae85U;
    ctx->state[2] = 0x3c6ef372U; ctx->state[3] = 0xa54ff53aU;
    ctx->state[4] = 0x510e527fU; ctx->state[5] = 0x9b05688cU;
    ctx->state[6] = 0x1f83d9abU; ctx->state[7] = 0x5be0cd19U;
    ctx->total_len = 0;
    ctx->buf_used = 0;
}

void tiku_sha256_update(tiku_sha256_ctx_t *ctx, const uint8_t *data, size_t len) {
    ctx->total_len += (uint64_t)len;
    while (len > 0) {
        size_t take = 64 - ctx->buf_used;
        if (take > len) take = len;
        memcpy(ctx->buf + ctx->buf_used, data, take);
        ctx->buf_used += take;
        data += take;
        len -= take;
        if (ctx->buf_used == 64) {
            sha256_transform(ctx, ctx->buf);
            ctx->buf_used = 0;
        }
    }
}

void tiku_sha256_final(tiku_sha256_ctx_t *ctx, uint8_t digest[32]) {
    uint64_t bits = ctx->total_len * 8ULL;
    int i;
    ctx->buf[ctx->buf_used++] = 0x80;
    if (ctx->buf_used > 56) {
        memset(ctx->buf + ctx->buf_used, 0, 64 - ctx->buf_used);
        sha256_transform(ctx, ctx->buf);
        ctx->buf_used = 0;
    }
    memset(ctx->buf + ctx->buf_used, 0, 56 - ctx->buf_used);
    for (i = 0; i < 8; i++) {
        ctx->buf[56 + i] = (uint8_t)(bits >> (56 - i * 8));
    }
    sha256_transform(ctx, ctx->buf);
    for (i = 0; i < 8; i++) {
        digest[i * 4 + 0] = (uint8_t)(ctx->state[i] >> 24);
        digest[i * 4 + 1] = (uint8_t)(ctx->state[i] >> 16);
        digest[i * 4 + 2] = (uint8_t)(ctx->state[i] >> 8);
        digest[i * 4 + 3] = (uint8_t)(ctx->state[i]);
    }
}

void tiku_sha256_hex(const uint8_t digest[32], char hex_out[65]) {
    static const char hx[] = "0123456789abcdef";
    int i;
    for (i = 0; i < 32; i++) {
        hex_out[i * 2] = hx[digest[i] >> 4];
        hex_out[i * 2 + 1] = hx[digest[i] & 0x0f];
    }
    hex_out[64] = '\0';
}

/* ---- URL & Private Host Validation ---- */
static int ci_eq_n(const char *a, const char *b, size_t n) {
    size_t i;
    for (i = 0; i < n; i++) {
        if (tolower((unsigned char)a[i]) != tolower((unsigned char)b[i])) return 0;
    }
    return 1;
}

int tiku_url_parse(const char *raw, tiku_url_t *out) {
    const char *p, *host_start, *host_end, *path_start;
    size_t hlen, plen;

    if (!raw || !out) return 0;
    memset(out, 0, sizeof(*out));
    for (p = raw; *p; p++) {
        unsigned char c = (unsigned char)*p;
        if (c <= 0x20 || c >= 0x7f || c == '#' || c == '\\') return 0;
    }

    if (ci_eq_n(raw, "https://", 8)) {
        strcpy(out->scheme, "https");
        out->is_https = 1;
        out->port = 443;
        p = raw + 8;
    } else if (ci_eq_n(raw, "http://", 7)) {
        strcpy(out->scheme, "http");
        out->is_https = 0;
        out->port = 80;
        p = raw + 7;
    } else {
        return 0;
    }

    path_start = strchr(p, '/');
    if (!path_start) {
        path_start = p + strlen(p);
    }
    /* Reject userinfo (@) in authority */
    {
        const char *q;
        for (q = p; q < path_start; q++) {
            if (*q == '@') return 0;
        }
    }

    if (*p == '[') {
        const char *rb = strchr(p, ']');
        if (!rb || rb >= path_start || rb == p + 1) return 0;
        host_start = p + 1;
        host_end = rb;
        if (rb + 1 < path_start) {
            long port_val;
            char *endp = NULL;
            if (rb[1] != ':') return 0;
            port_val = strtol(rb + 2, &endp, 10);
            if (!endp || endp != path_start || port_val <= 0 || port_val > 65535) return 0;
            out->port = (int)port_val;
        }
    } else {
        const char *colon = NULL;
        const char *q;
        for (q = p; q < path_start; q++) {
            if (*q == ':') {
                if (colon) return 0;
                colon = q;
            }
        }
        host_start = p;
        if (colon) {
            long port_val;
            char *endp = NULL;
            host_end = colon;
            port_val = strtol(colon + 1, &endp, 10);
            if (!endp || endp != path_start || port_val <= 0 || port_val > 65535) return 0;
            out->port = (int)port_val;
        } else {
            host_end = path_start;
        }
    }

    hlen = (size_t)(host_end - host_start);
    if (hlen == 0 || hlen >= sizeof(out->host)) return 0;
    memcpy(out->host, host_start, hlen);
    out->host[hlen] = '\0';
    {
        size_t i;
        for (i = 0; i < hlen; i++) out->host[i] = (char)tolower((unsigned char)out->host[i]);
    }

    /* Build Host header */
    {
        int default_port = (out->is_https && out->port == 443) || (!out->is_https && out->port == 80);
        int is_v6 = strchr(out->host, ':') != NULL;
        if (default_port) {
            snprintf(out->host_header, sizeof(out->host_header), is_v6 ? "[%s]" : "%s", out->host);
        } else {
            snprintf(out->host_header, sizeof(out->host_header), is_v6 ? "[%s]:%d" : "%s:%d", out->host, out->port);
        }
    }

    if (*path_start == '\0') {
        strcpy(out->path, "/");
    } else {
        plen = strlen(path_start);
        if (plen >= sizeof(out->path)) return 0;
        memcpy(out->path, path_start, plen + 1);
    }
    return 1;
}

static int parse_ipv4_octets(const char *host, int oct[4]) {
    int count = 0;
    const char *p = host;
    while (*p && count < 4) {
        int val = 0, digits = 0;
        if (!isdigit((unsigned char)*p)) return 0;
        if (*p == '0' && isdigit((unsigned char)p[1])) return 0; /* reject octal */
        while (isdigit((unsigned char)*p)) {
            val = val * 10 + (*p - '0');
            if (val > 255) return 0;
            digits++;
            p++;
        }
        if (digits == 0) return 0;
        oct[count++] = val;
        if (*p == '.') {
            if (count == 4) return 0;
            p++;
        } else if (*p != '\0') {
            return 0;
        }
    }
    return count == 4 && *p == '\0';
}

int tiku_is_private_host(const char *host) {
    size_t len;
    int oct[4];
    if (!host || !host[0]) return 0;
    len = strlen(host);
    if (strcmp(host, "localhost") == 0) return 1;
    if (len > 10 && strcmp(host + len - 10, ".localhost") == 0) return 1;
    if (strcmp(host, "::1") == 0) return 1;
    if (strchr(host, ':') != NULL) {
        /* fc00::/7 (ULA) or fe80::/10 (link-local) */
        if (len >= 2 && host[0] == 'f' && (host[1] == 'c' || host[1] == 'd')) return 1;
        if (len >= 3 && host[0] == 'f' && host[1] == 'e' &&
            (host[2] == '8' || host[2] == '9' || host[2] == 'a' || host[2] == 'b')) return 1;
        return 0;
    }
    if (parse_ipv4_octets(host, oct)) {
        if (oct[0] == 127 || oct[0] == 10) return 1;
        if (oct[0] == 172 && oct[1] >= 16 && oct[1] <= 31) return 1;
        if (oct[0] == 192 && oct[1] == 168) return 1;
        if (oct[0] == 169 && oct[1] == 254) return 1;
    }
    return 0;
}

int tiku_url_allowed_for_v2(const tiku_url_t *u) {
    if (!u) return 0;
    if (u->is_https) return 1;
    return tiku_is_private_host(u->host);
}

int tiku_spki_pin_matches(const uint8_t spki_sha256[32], const char *pin_primary, const char *pin_backup) {
    int has_primary = pin_primary && pin_primary[0] != '\0';
    int has_backup = pin_backup && pin_backup[0] != '\0';
    uint8_t expected[32];
    uint8_t diff;
    int i;

    if (!has_primary && !has_backup) return 1;
    if (has_primary && tiku_hex_decode(pin_primary, expected, 32)) {
        diff = 0;
        for (i = 0; i < 32; i++) diff |= (uint8_t)(spki_sha256[i] ^ expected[i]);
        if (diff == 0) return 1;
    }
    if (has_backup && tiku_hex_decode(pin_backup, expected, 32)) {
        diff = 0;
        for (i = 0; i < 32; i++) diff |= (uint8_t)(spki_sha256[i] ^ expected[i]);
        if (diff == 0) return 1;
    }
    return 0;
}

size_t tiku_http_parse_response_head(
    const char *buf,
    size_t len,
    int *status_code,
    int *is_chunked,
    int64_t *content_length
) {
    const char *end = NULL;
    size_t i;
    const char *line, *line_end;

    if (!buf || len < 16) return 0;
    for (i = 0; i + 3 < len; i++) {
        if (buf[i] == '\r' && buf[i + 1] == '\n' && buf[i + 2] == '\r' && buf[i + 3] == '\n') {
            end = buf + i + 4;
            break;
        }
    }
    if (!end) return 0;

    if (status_code) *status_code = 0;
    if (is_chunked) *is_chunked = 0;
    if (content_length) *content_length = -1;

    if (strncmp(buf, "HTTP/1.", 7) != 0) return 0;
    line_end = strstr(buf, "\r\n");
    if (!line_end || line_end >= end) return 0;
    {
        const char *sp = strchr(buf, ' ');
        if (!sp || sp >= line_end) return 0;
        while (sp < line_end && *sp == ' ') sp++;
        if (sp + 3 > line_end || !isdigit((unsigned char)sp[0]) || !isdigit((unsigned char)sp[1]) || !isdigit((unsigned char)sp[2])) {
            return 0;
        }
        if (status_code) {
            *status_code = (sp[0] - '0') * 100 + (sp[1] - '0') * 10 + (sp[2] - '0');
        }
    }

    line = line_end + 2;
    while (line < end - 2) {
        const char *colon;
        line_end = strstr(line, "\r\n");
        if (!line_end || line_end > end - 2) break;
        colon = memchr(line, ':', (size_t)(line_end - line));
        if (colon) {
            size_t nlen = (size_t)(colon - line);
            const char *val = colon + 1;
            while (val < line_end && (*val == ' ' || *val == '\t')) val++;
            if (nlen == 14 && ci_eq_n(line, "content-length", 14)) {
                char num[32];
                size_t vlen = (size_t)(line_end - val);
                if (vlen > 0 && vlen < sizeof(num)) {
                    char *ep = NULL;
                    long long cl;
                    memcpy(num, val, vlen);
                    num[vlen] = '\0';
                    cl = strtoll(num, &ep, 10);
                    if (ep && *ep == '\0' && cl >= 0 && content_length) {
                        *content_length = (int64_t)cl;
                    }
                }
            } else if (nlen == 17 && ci_eq_n(line, "transfer-encoding", 17)) {
                size_t vlen = (size_t)(line_end - val);
                size_t j;
                for (j = 0; j + 7 <= vlen; j++) {
                    if (ci_eq_n(val + j, "chunked", 7)) {
                        if (is_chunked) *is_chunked = 1;
                        break;
                    }
                }
            }
        }
        line = line_end + 2;
    }
    return (size_t)(end - buf);
}

void tiku_http_response_free(tiku_http_response_t *resp) {
    if (resp && resp->body) {
        free(resp->body);
        resp->body = NULL;
        resp->body_len = 0;
    }
}

/* ---- Network Transport (mbed TLS 3.6 LTS for TLS 1.2/1.3 + WinSock/POSIX) ---- */
#ifdef TIKU_USE_MBEDTLS

typedef struct {
    int is_https;
    mbedtls_net_context net;
    mbedtls_ssl_context ssl;
    mbedtls_ssl_config conf;
    mbedtls_x509_crt cacert;
    mbedtls_ctr_drbg_context ctr_drbg;
    mbedtls_entropy_context entropy;
} tiku_conn_t;

static void conn_init(tiku_conn_t *c) {
    memset(c, 0, sizeof(*c));
    mbedtls_net_init(&c->net);
    mbedtls_ssl_init(&c->ssl);
    mbedtls_ssl_config_init(&c->conf);
    mbedtls_x509_crt_init(&c->cacert);
    mbedtls_ctr_drbg_init(&c->ctr_drbg);
    mbedtls_entropy_init(&c->entropy);
}

static void conn_free(tiku_conn_t *c) {
    if (c->is_https) {
        mbedtls_ssl_close_notify(&c->ssl);
    }
    mbedtls_net_free(&c->net);
    mbedtls_ssl_free(&c->ssl);
    mbedtls_ssl_config_free(&c->conf);
    mbedtls_x509_crt_free(&c->cacert);
    mbedtls_ctr_drbg_free(&c->ctr_drbg);
    mbedtls_entropy_free(&c->entropy);
}

static int verify_leaf_spki_pin(mbedtls_ssl_context *ssl) {
    const mbedtls_x509_crt *peer;
    uint8_t der_buf[2048];
    int der_len;
    uint8_t digest[32];
    tiku_sha256_ctx_t sha;

    if (TIKU_SPKI_PIN_PRIMARY[0] == '\0' && TIKU_SPKI_PIN_BACKUP[0] == '\0') {
        return 1;
    }
    peer = mbedtls_ssl_get_peer_cert(ssl);
    if (!peer) return 0;
    der_len = mbedtls_pk_write_pubkey_der((mbedtls_pk_context *)&peer->pk, der_buf, sizeof(der_buf));
    if (der_len <= 0) return 0;
    tiku_sha256_init(&sha);
    tiku_sha256_update(&sha, der_buf + (sizeof(der_buf) - (size_t)der_len), (size_t)der_len);
    tiku_sha256_final(&sha, digest);
    return tiku_spki_pin_matches(digest, TIKU_SPKI_PIN_PRIMARY, TIKU_SPKI_PIN_BACKUP);
}

static int load_extra_ca_if_configured(mbedtls_x509_crt *cacert) {
    const char *path = getenv("TIKU_BOOTSTRAP_EXTRA_CA_PEM");
    if (!path || !path[0]) return 0;
    return mbedtls_x509_crt_parse_file(cacert, path);
}

static int conn_open(tiku_conn_t *c, const tiku_url_t *u, int *tls_error_out) {
    char port_str[16];
    int ret;

    conn_init(c);
    c->is_https = u->is_https;
    snprintf(port_str, sizeof(port_str), "%d", u->port);

    if (mbedtls_net_connect(&c->net, u->host, port_str, MBEDTLS_NET_PROTO_TCP) != 0) {
        conn_free(c);
        return 0;
    }

    /* Apply 15s socket read/write timeout */
#ifdef _WIN32
    {
        DWORD timeout_ms = 15000;
        setsockopt((SOCKET)c->net.fd, SOL_SOCKET, SO_RCVTIMEO, (const char *)&timeout_ms, sizeof(timeout_ms));
        setsockopt((SOCKET)c->net.fd, SOL_SOCKET, SO_SNDTIMEO, (const char *)&timeout_ms, sizeof(timeout_ms));
    }
#endif

    if (!u->is_https) {
        return 1;
    }

    if (psa_crypto_init() != PSA_SUCCESS) {
        if (tls_error_out) *tls_error_out = 1;
        conn_free(c);
        return 0;
    }

    if (mbedtls_ctr_drbg_seed(&c->ctr_drbg, mbedtls_entropy_func, &c->entropy,
                              (const unsigned char *)"tiku-bootstrap", 14) != 0) {
        if (tls_error_out) *tls_error_out = 1;
        conn_free(c);
        return 0;
    }

    /* Load independent embedded root CA bundle (never relies on Win7 system store). */
    ret = mbedtls_x509_crt_parse(&c->cacert, (const unsigned char *)TIKU_BUILTIN_CA_BUNDLE_PEM,
                                 sizeof(TIKU_BUILTIN_CA_BUNDLE_PEM));
    if (ret < 0) {
        if (tls_error_out) *tls_error_out = 1;
        conn_free(c);
        return 0;
    }
    (void)load_extra_ca_if_configured(&c->cacert);

    if (mbedtls_ssl_config_defaults(&c->conf, MBEDTLS_SSL_IS_CLIENT,
                                    MBEDTLS_SSL_TRANSPORT_STREAM,
                                    MBEDTLS_SSL_PRESET_DEFAULT) != 0) {
        if (tls_error_out) *tls_error_out = 1;
        conn_free(c);
        return 0;
    }
    mbedtls_ssl_conf_min_tls_version(&c->conf, MBEDTLS_SSL_VERSION_TLS1_2);
    mbedtls_ssl_conf_authmode(&c->conf, MBEDTLS_SSL_VERIFY_REQUIRED);
    mbedtls_ssl_conf_ca_chain(&c->conf, &c->cacert, NULL);
    mbedtls_ssl_conf_rng(&c->conf, mbedtls_ctr_drbg_random, &c->ctr_drbg);

    if (mbedtls_ssl_setup(&c->ssl, &c->conf) != 0 ||
        mbedtls_ssl_set_hostname(&c->ssl, u->host) != 0) {
        if (tls_error_out) *tls_error_out = 1;
        conn_free(c);
        return 0;
    }
    mbedtls_ssl_set_bio(&c->ssl, &c->net, mbedtls_net_send, mbedtls_net_recv, NULL);

    while ((ret = mbedtls_ssl_handshake(&c->ssl)) != 0) {
        if (ret != MBEDTLS_ERR_SSL_WANT_READ && ret != MBEDTLS_ERR_SSL_WANT_WRITE) {
            if (tls_error_out) *tls_error_out = 1;
            conn_free(c);
            return 0;
        }
    }
    if (mbedtls_ssl_get_verify_result(&c->ssl) != 0 || !verify_leaf_spki_pin(&c->ssl)) {
        if (tls_error_out) *tls_error_out = 1;
        conn_free(c);
        return 0;
    }
    return 1;
}

static int conn_write_all(tiku_conn_t *c, const uint8_t *data, size_t len) {
    size_t sent = 0;
    while (sent < len) {
        int n = c->is_https
            ? mbedtls_ssl_write(&c->ssl, data + sent, len - sent)
            : mbedtls_net_send(&c->net, data + sent, len - sent);
        if (n == MBEDTLS_ERR_SSL_WANT_READ || n == MBEDTLS_ERR_SSL_WANT_WRITE) continue;
        if (n <= 0) return 0;
        sent += (size_t)n;
    }
    return 1;
}

static int conn_read_some(tiku_conn_t *c, uint8_t *buf, size_t cap) {
    for (;;) {
        int n = c->is_https
            ? mbedtls_ssl_read(&c->ssl, buf, cap)
            : mbedtls_net_recv(&c->net, buf, cap);
        if (n == MBEDTLS_ERR_SSL_WANT_READ || n == MBEDTLS_ERR_SSL_WANT_WRITE) continue;
        if (n == MBEDTLS_ERR_SSL_PEER_CLOSE_NOTIFY) return 0;
        return n;
    }
}

typedef int (*body_sink_fn)(void *ctx, const uint8_t *data, size_t len);

static int send_http_request(
    tiku_conn_t *c,
    const char *method,
    const tiku_url_t *u,
    const tiku_http_header_t *headers,
    size_t header_count,
    const char *req_body,
    size_t req_body_len
) {
    char head[4096];
    int n = snprintf(head, sizeof(head),
                     "%s %s HTTP/1.1\r\n"
                     "Host: %s\r\n"
                     "User-Agent: %s\r\n"
                     "Connection: close\r\n"
                     "Accept-Encoding: identity\r\n",
                     method, u->path, u->host_header, TIKU_BOOTSTRAP_USER_AGENT);
    size_t i;
    if (n <= 0 || (size_t)n >= sizeof(head)) return 0;
    for (i = 0; i < header_count; i++) {
        int m = snprintf(head + n, sizeof(head) - (size_t)n, "%s: %s\r\n", headers[i].name, headers[i].value);
        if (m <= 0 || (size_t)(n + m) >= sizeof(head)) return 0;
        n += m;
    }
    if (req_body && req_body_len > 0) {
        int m = snprintf(head + n, sizeof(head) - (size_t)n, "Content-Length: %zu\r\n\r\n", req_body_len);
        if (m <= 0 || (size_t)(n + m) >= sizeof(head)) return 0;
        n += m;
    } else if (strcmp(method, "POST") == 0) {
        int m = snprintf(head + n, sizeof(head) - (size_t)n, "Content-Length: 0\r\n\r\n");
        if (m <= 0 || (size_t)(n + m) >= sizeof(head)) return 0;
        n += m;
    } else {
        int m = snprintf(head + n, sizeof(head) - (size_t)n, "\r\n");
        if (m <= 0 || (size_t)(n + m) >= sizeof(head)) return 0;
        n += m;
    }
    if (!conn_write_all(c, (const uint8_t *)head, (size_t)n)) return 0;
    if (req_body && req_body_len > 0) {
        if (!conn_write_all(c, (const uint8_t *)req_body, req_body_len)) return 0;
    }
    return 1;
}

static int read_chunked_stream(
    tiku_conn_t *c,
    const uint8_t *initial,
    size_t initial_len,
    size_t max_bytes,
    body_sink_fn sink,
    void *sink_ctx
) {
    uint8_t buf[16384];
    size_t used = 0, total = 0;
    if (initial_len > sizeof(buf)) return 0;
    if (initial_len > 0) {
        memcpy(buf, initial, initial_len);
        used = initial_len;
    }
    for (;;) {
        char *crlf = NULL;
        size_t chunk_size = 0;
        while (!crlf) {
            size_t i;
            for (i = 0; i + 1 < used; i++) {
                if (buf[i] == '\r' && buf[i + 1] == '\n') {
                    crlf = (char *)(buf + i);
                    break;
                }
            }
            if (!crlf) {
                int r;
                if (used >= sizeof(buf)) return 0;
                r = conn_read_some(c, buf + used, sizeof(buf) - used);
                if (r <= 0) return 0;
                used += (size_t)r;
            }
        }
        {
            char sz_str[32];
            size_t slen = (size_t)(crlf - (char *)buf);
            char *semi;
            char *ep = NULL;
            unsigned long v;
            if (slen == 0 || slen >= sizeof(sz_str)) return 0;
            memcpy(sz_str, buf, slen);
            sz_str[slen] = '\0';
            semi = strchr(sz_str, ';');
            if (semi) *semi = '\0';
            v = strtoul(sz_str, &ep, 16);
            if (!ep || (*ep != '\0' && *ep != ' ')) return 0;
            chunk_size = (size_t)v;
        }
        {
            size_t consume = (size_t)((uint8_t *)crlf - buf) + 2;
            memmove(buf, buf + consume, used - consume);
            used -= consume;
        }
        if (chunk_size == 0) {
            return 1;
        }
        if (chunk_size > max_bytes || total + chunk_size > max_bytes) return 0;
        {
            size_t rem = chunk_size;
            while (rem > 0) {
                if (used == 0) {
                    int r = conn_read_some(c, buf, sizeof(buf));
                    if (r <= 0) return 0;
                    used = (size_t)r;
                }
                {
                    size_t take = used < rem ? used : rem;
                    if (!sink(sink_ctx, buf, take)) return 0;
                    total += take;
                    rem -= take;
                    memmove(buf, buf + take, used - take);
                    used -= take;
                }
            }
            /* Trailing CRLF after chunk payload */
            while (used < 2) {
                int r = conn_read_some(c, buf + used, sizeof(buf) - used);
                if (r <= 0) return 0;
                used += (size_t)r;
            }
            if (buf[0] != '\r' || buf[1] != '\n') return 0;
            memmove(buf, buf + 2, used - 2);
            used -= 2;
        }
    }
}

static int http_execute_streaming(
    const char *method,
    const char *url_str,
    const tiku_http_header_t *headers,
    size_t header_count,
    const char *req_body,
    size_t req_body_len,
    size_t max_bytes,
    body_sink_fn sink,
    void *sink_ctx,
    int *status_out,
    int *redirect_out,
    int *tls_error_out
) {
    tiku_url_t u;
    tiku_conn_t c;
    uint8_t hbuf[16384];
    size_t hused = 0, head_len = 0;
    int status = 0, chunked = 0;
    int64_t content_length = -1;
    int ok = 0;

    if (status_out) *status_out = 0;
    if (redirect_out) *redirect_out = 0;
    if (tls_error_out) *tls_error_out = 0;

    if (!tiku_url_parse(url_str, &u) || !tiku_url_allowed_for_v2(&u)) return 0;
    if (!conn_open(&c, &u, tls_error_out)) return 0;
    if (!send_http_request(&c, method, &u, headers, header_count, req_body, req_body_len)) {
        conn_free(&c);
        return 0;
    }

    while (head_len == 0) {
        int r;
        if (hused >= sizeof(hbuf)) {
            conn_free(&c);
            return 0;
        }
        r = conn_read_some(&c, hbuf + hused, sizeof(hbuf) - hused);
        if (r <= 0) {
            conn_free(&c);
            return 0;
        }
        hused += (size_t)r;
        head_len = tiku_http_parse_response_head((const char *)hbuf, hused, &status, &chunked, &content_length);
    }

    if (status_out) *status_out = status;
    if (status >= 300 && status < 400) {
        /* Strict AllowAutoRedirect = false */
        if (redirect_out) *redirect_out = 1;
        conn_free(&c);
        return 1;
    }
    if (content_length > 0 && (uint64_t)content_length > (uint64_t)max_bytes) {
        conn_free(&c);
        return 0;
    }

    if (chunked) {
        ok = read_chunked_stream(&c, hbuf + head_len, hused - head_len, max_bytes, sink, sink_ctx);
    } else {
        size_t total = 0;
        size_t init_body = hused - head_len;
        if (content_length >= 0 && (int64_t)init_body > content_length) {
            init_body = (size_t)content_length;
        }
        if (init_body > max_bytes) {
            conn_free(&c);
            return 0;
        }
        if (init_body > 0) {
            if (!sink(sink_ctx, hbuf + head_len, init_body)) {
                conn_free(&c);
                return 0;
            }
            total += init_body;
        }
        ok = 1;
        while (content_length < 0 || (int64_t)total < content_length) {
            uint8_t rbuf[16384];
            int r = conn_read_some(&c, rbuf, sizeof(rbuf));
            if (r == 0) break;
            if (r < 0) { ok = 0; break; }
            {
                size_t take = (size_t)r;
                if (content_length >= 0 && (int64_t)(total + take) > content_length) {
                    take = (size_t)(content_length - (int64_t)total);
                }
                if (total + take > max_bytes) { ok = 0; break; }
                if (take > 0 && !sink(sink_ctx, rbuf, take)) { ok = 0; break; }
                total += take;
            }
        }
        if (ok && content_length >= 0 && (int64_t)total != content_length) {
            ok = 0;
        }
    }

    conn_free(&c);
    return ok;
}

typedef struct {
    char *buf;
    size_t len;
    size_t cap;
    size_t max_bytes;
} mem_sink_t;

static int mem_sink_write(void *ctx, const uint8_t *data, size_t len) {
    mem_sink_t *s = (mem_sink_t *)ctx;
    if (s->len + len > s->max_bytes) return 0;
    if (s->len + len + 1 > s->cap) {
        size_t ncap = s->cap ? s->cap * 2 : 4096;
        char *nb;
        while (ncap < s->len + len + 1) ncap *= 2;
        if (ncap > s->max_bytes + 1) ncap = s->max_bytes + 1;
        nb = (char *)realloc(s->buf, ncap);
        if (!nb) return 0;
        s->buf = nb;
        s->cap = ncap;
    }
    memcpy(s->buf + s->len, data, len);
    s->len += len;
    s->buf[s->len] = '\0';
    return 1;
}

int tiku_http_request_buffer(
    const char *method,
    const char *url_str,
    const tiku_http_header_t *headers,
    size_t header_count,
    const char *req_body,
    size_t req_body_len,
    size_t max_body_bytes,
    tiku_http_response_t *resp
) {
    mem_sink_t sink;
    int ok;
    if (!resp) return 0;
    memset(resp, 0, sizeof(*resp));
    memset(&sink, 0, sizeof(sink));
    sink.max_bytes = max_body_bytes;

    ok = http_execute_streaming(method, url_str, headers, header_count, req_body, req_body_len,
                                max_body_bytes, mem_sink_write, &sink,
                                &resp->status_code, &resp->is_redirect, &resp->tls_error);
    if (!ok) {
        free(sink.buf);
        return 0;
    }
    resp->body = sink.buf;
    resp->body_len = sink.len;
    return 1;
}

typedef struct {
    FILE *fp;
    tiku_sha256_ctx_t sha;
    size_t written;
    int reject_non200;
} file_sink_t;

static int file_sink_write(void *ctx, const uint8_t *data, size_t len) {
    file_sink_t *s = (file_sink_t *)ctx;
    if (fwrite(data, 1, len, s->fp) != len) return 0;
    tiku_sha256_update(&s->sha, data, len);
    s->written += len;
    return 1;
}

int tiku_http_download_file(
    const char *url_str,
    const tiku_http_header_t *headers,
    size_t header_count,
    const char *dest_path,
    size_t max_bytes,
    char sha256_hex_out[65],
    size_t *bytes_written_out,
    int *status_out
) {
    file_sink_t sink;
    int status = 0, redir = 0, tls_err = 0, ok;
    uint8_t digest[32];

    if (sha256_hex_out) sha256_hex_out[0] = '\0';
    if (bytes_written_out) *bytes_written_out = 0;
    if (status_out) *status_out = 0;

    memset(&sink, 0, sizeof(sink));
    tiku_sha256_init(&sink.sha);
    sink.fp = fopen(dest_path, "wb");
    if (!sink.fp) return 0;

    ok = http_execute_streaming("GET", url_str, headers, header_count, NULL, 0,
                                max_bytes, file_sink_write, &sink,
                                &status, &redir, &tls_err);
    fclose(sink.fp);
    if (status_out) *status_out = status;
    if (!ok || redir || status != 200 || sink.written == 0) {
        remove(dest_path);
        return 0;
    }
    tiku_sha256_final(&sink.sha, digest);
    if (sha256_hex_out) tiku_sha256_hex(digest, sha256_hex_out);
    if (bytes_written_out) *bytes_written_out = sink.written;
    return 1;
}

#else

int tiku_http_request_buffer(
    const char *method,
    const char *url_str,
    const tiku_http_header_t *headers,
    size_t header_count,
    const char *req_body,
    size_t req_body_len,
    size_t max_body_bytes,
    tiku_http_response_t *resp
) {
    (void)method; (void)url_str; (void)headers; (void)header_count;
    (void)req_body; (void)req_body_len; (void)max_body_bytes;
    if (resp) memset(resp, 0, sizeof(*resp));
    return 0;
}

int tiku_http_download_file(
    const char *url_str,
    const tiku_http_header_t *headers,
    size_t header_count,
    const char *dest_path,
    size_t max_bytes,
    char sha256_hex_out[65],
    size_t *bytes_written_out,
    int *status_out
) {
    (void)url_str; (void)headers; (void)header_count; (void)dest_path;
    (void)max_bytes; (void)sha256_hex_out; (void)bytes_written_out; (void)status_out;
    return 0;
}

#endif
