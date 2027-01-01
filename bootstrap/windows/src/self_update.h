#ifndef TIKU_SELF_UPDATE_H
#define TIKU_SELF_UPDATE_H

#include <stddef.h>
#include <stdint.h>

typedef struct tiku_update_manifest {
    char version[32];
    char min_version[32];
    char arch_url_path[256];
    char arch_sha256[65];
} tiku_update_manifest_t;

/* Compare semantic versions "MAJOR.MINOR.PATCH". Returns <0, 0, or >0. */
int tiku_semver_compare(const char *a, const char *b);

/* Verify Ed25519 signature (base64 64-byte sig) over manifest_json using 32-byte pubkey,
 * and parse target arch ("x64" or "x86") download path & SHA-256. */
int tiku_self_update_verify_manifest(
    const char *manifest_json,
    size_t manifest_len,
    const char *sig_base64,
    const uint8_t pubkey[32],
    const char *arch,
    tiku_update_manifest_t *out
);

/* Check and apply signed HTTPS self-update from origin (e.g., https://tiku.example.com).
 * Minimizes window with SW_MINIMIZE = 6 before downloading update binary,
 * verifies Ed25519 + SHA-256, and performs atomic swap with rollback.
 * Returns TIKU_EXIT_OK (whether up-to-date or updated) or error exit code. */
int tiku_self_update_run(const char *origin, const char *pubkey_hex);

#endif /* TIKU_SELF_UPDATE_H */
