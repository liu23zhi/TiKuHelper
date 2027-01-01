#ifndef TIKU_CONFIG_H
#define TIKU_CONFIG_H

#define TIKU_BOOTSTRAP_VERSION "1.0.0"
#define TIKU_BOOTSTRAP_USER_AGENT "TikuBootstrap/" TIKU_BOOTSTRAP_VERSION " (Windows; mbedTLS)"
#define TIKU_PROTOCOL_HEADER "X-Tiku-Script-Protocol"
#define TIKU_PROTOCOL_VERSION "2"
#define TIKU_START_HEADER "X-Script-Start"
#define TIKU_START_VALUE "1"

#define TIKU_MAX_PAYLOAD_BYTES (64UL * 1024UL * 1024UL)
#define TIKU_MAX_JSON_BYTES (256UL * 1024UL)
#define TIKU_BUSY_MAX_RETRIES 3
#define TIKU_BUSY_BACKOFF_MS 1200

/* Optional dual SPKI SHA-256 hex pins (primary + backup for zero-downtime key rotation).
 * Leave empty to verify using the independent embedded root CA bundle (and optional extra CA). */
#ifndef TIKU_SPKI_PIN_PRIMARY
#define TIKU_SPKI_PIN_PRIMARY ""
#endif
#ifndef TIKU_SPKI_PIN_BACKUP
#define TIKU_SPKI_PIN_BACKUP ""
#endif

/* Optional compile-time Ed25519 manifest public key (64 hex chars = 32 raw bytes).
 * Can also be overridden via --manifest-pubkey for verification testing. */
#ifndef TIKU_MANIFEST_ED25519_PUBKEY_HEX
#define TIKU_MANIFEST_ED25519_PUBKEY_HEX ""
#endif

/* Standard exit codes */
#define TIKU_EXIT_OK 0
#define TIKU_EXIT_USAGE 2
#define TIKU_EXIT_WINDOW_POLICY 3
#define TIKU_EXIT_NETWORK 4
#define TIKU_EXIT_TLS_VERIFY 5
#define TIKU_EXIT_PROTOCOL 6
#define TIKU_EXIT_LEGACY_DISABLED 7
#define TIKU_EXIT_BUSY 8
#define TIKU_EXIT_HASH_MISMATCH 9
#define TIKU_EXIT_LAUNCH_FAILED 10
#define TIKU_EXIT_UPDATE_FAILED 11

#endif /* TIKU_CONFIG_H */
