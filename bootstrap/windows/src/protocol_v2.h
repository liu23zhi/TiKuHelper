#ifndef TIKU_PROTOCOL_V2_H
#define TIKU_PROTOCOL_V2_H

#include <stddef.h>

typedef struct tiku_v2_manifest {
    int protocol;
    char download_url[1024];
    char activation_token[512];
    char sha256[65];
    char bootstrap_b64[65536];
    int debug_mode;
    int managed;
    char aux_device_sn[9];
} tiku_v2_manifest_t;

/* Parse and strictly validate JSON response from POST /exchange-bootstrap-v2. */
int tiku_v2_parse_manifest(const char *json, size_t len, tiku_v2_manifest_t *out);

/* Execute complete v2 bootstrap flow:
 * 1) GET entry (X-Tiku-Script-Protocol: 2)
 * 2) POST entry (X-Script-Start: 1, X-Tiku-Script-Protocol: 2) with 409 busy retry
 * 3) POST exchangeUrl carrying aux_device_sn -> manifest
 * 4) Mandatory SW_MINIMIZE (6) at download start
 * 5) Stream GET downloadUrl (64 MiB cap) + SHA-256 verification
 * 6) Launch ChaoXing-Plus (--staged-boot [+ --console] [+ --aux-device-sn])
 *    passing CXPLUS_SCRIPT_BOOTSTRAP_B64 and CXPLUS_AUX_DEVICE_SN in child env.
 * Returns a TIKU_EXIT_* status code. */
int tiku_v2_run_entry(const char *entry_url, const char *aux_device_sn);

#endif /* TIKU_PROTOCOL_V2_H */
