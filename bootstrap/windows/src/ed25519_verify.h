#ifndef TIKU_ED25519_VERIFY_H
#define TIKU_ED25519_VERIFY_H

#include <stddef.h>
#include <stdint.h>

/* RFC 8032 Ed25519 detached signature verification (pure C99, zero external deps).
 * sig: 64 bytes, msg: arbitrary length, pk: 32 bytes.
 * Returns 1 if valid, 0 if invalid. */
int tiku_ed25519_verify(const uint8_t sig[64], const uint8_t *msg, size_t msg_len, const uint8_t pk[32]);

/* Decode hex string to exact byte count. Returns 1 on success. */
int tiku_hex_decode(const char *hex, uint8_t *out, size_t out_len);

/* Decode standard Base64 into out. Returns decoded length, or 0 on error. */
size_t tiku_base64_decode(const char *b64, uint8_t *out, size_t out_cap);

#endif /* TIKU_ED25519_VERIFY_H */
