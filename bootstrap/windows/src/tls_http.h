#ifndef TIKU_TLS_HTTP_H
#define TIKU_TLS_HTTP_H

#include <stddef.h>
#include <stdint.h>

typedef struct tiku_url {
    char scheme[16];     /* "https" or "http" */
    char host[256];      /* hostname or IPv6 literal without brackets */
    char host_header[272]; /* host[:port] for Host header */
    int port;            /* 443, 80, or explicit port */
    char path[1024];     /* starts with '/' */
    int is_https;
} tiku_url_t;

typedef struct tiku_http_header {
    const char *name;
    const char *value;
} tiku_http_header_t;

typedef struct tiku_http_response {
    int status_code;
    char *body;
    size_t body_len;
    int is_redirect;
    int tls_error;
} tiku_http_response_t;

/* Parse and validate an HTTP/HTTPS URL. Rejects credentials, fragments, control chars. */
int tiku_url_parse(const char *raw, tiku_url_t *out);

/* Return 1 if host is loopback or RFC1918/link-local/ULA private address. */
int tiku_is_private_host(const char *host);

/* Enforce v2 transport security: https:// always allowed; http:// ONLY on private hosts. */
int tiku_url_allowed_for_v2(const tiku_url_t *u);

/* Streaming SHA-256 (portable C99, used for payload integrity and SPKI pin matching). */
typedef struct tiku_sha256_ctx {
    uint32_t state[8];
    uint64_t total_len;
    uint8_t buf[64];
    size_t buf_used;
} tiku_sha256_ctx_t;

void tiku_sha256_init(tiku_sha256_ctx_t *ctx);
void tiku_sha256_update(tiku_sha256_ctx_t *ctx, const uint8_t *data, size_t len);
void tiku_sha256_final(tiku_sha256_ctx_t *ctx, uint8_t digest[32]);
void tiku_sha256_hex(const uint8_t digest[32], char hex_out[65]);

/* Parse HTTP/1.x status line and headers (Content-Length / Transfer-Encoding: chunked).
 * Returns header byte length (including \r\n\r\n), or 0 if incomplete/malformed. */
size_t tiku_http_parse_response_head(
    const char *buf,
    size_t len,
    int *status_code,
    int *is_chunked,
    int64_t *content_length
);

/* Verify a 32-byte SPKI SHA-256 digest against primary/backup hex pins (constant-time).
 * If both pins are empty, returns 1 (pinning disabled, CA verification applies). */
int tiku_spki_pin_matches(const uint8_t spki_sha256[32], const char *pin_primary, const char *pin_backup);

/* Perform HTTP/HTTPS request in memory (bounded by max_body_bytes).
 * Strict AllowAutoRedirect = false: 3xx responses are returned without following.
 * Returns 1 on transport success (check resp->status_code), 0 on network/TLS error. */
int tiku_http_request_buffer(
    const char *method,
    const char *url_str,
    const tiku_http_header_t *headers,
    size_t header_count,
    const char *req_body,
    size_t req_body_len,
    size_t max_body_bytes,
    tiku_http_response_t *resp
);

/* Perform HTTP/HTTPS GET streaming directly to dest_path, bounded by max_bytes,
 * computing SHA-256 hex into sha256_hex_out. Rejects 3xx redirects.
 * Returns 1 on HTTP 200 and full write, 0 on error (status_out receives HTTP status if any). */
int tiku_http_download_file(
    const char *url_str,
    const tiku_http_header_t *headers,
    size_t header_count,
    const char *dest_path,
    size_t max_bytes,
    char sha256_hex_out[65],
    size_t *bytes_written_out,
    int *status_out
);

void tiku_http_response_free(tiku_http_response_t *resp);

#endif /* TIKU_TLS_HTTP_H */
