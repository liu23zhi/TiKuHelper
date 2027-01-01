#include "tiku_config.h"
#include "aux_hid_detect.h"
#include "protocol_v2.h"
#include "self_update.h"
#include "window_policy.h"

#include <stdio.h>
#include <string.h>

#ifdef _WIN32
#define WIN32_LEAN_AND_MEAN
#include <winsock2.h>
#include <windows.h>
#endif

static void print_usage(void) {
    fprintf(stdout,
            "TikuBootstrap %s (Windows 7 RTM - Windows 11 pure launcher)\n"
            "Usage:\n"
            "  TikuBootstrap.exe --entry <https://script-entry-url> [--aux-device-sn <8HEX>]\n"
            "  TikuBootstrap.exe --check-update <https://origin> [--manifest-pubkey <64HEX>]\n"
            "  TikuBootstrap.exe --self-test-minimize\n"
            "  TikuBootstrap.exe --version\n",
            TIKU_BOOTSTRAP_VERSION);
}

int main(int argc, char **argv) {
    /* STEP 1 (FIRST LINE): Immediately capture any connected CH552 auxiliary
     * device chip unique ID (VID 1209 / PID C55D) BEFORE argument or network
     * work so unplugging right after startup still preserves the SN. */
    char captured_sn[9];
    int captured_live = 0;
    const char *entry_url = NULL;
    const char *update_origin = NULL;
    const char *manifest_pubkey = NULL;
    int self_test_minimize = 0;
    int i;
    int rc = TIKU_EXIT_OK;

    (void)tiku_aux_hid_capture_first_step(captured_sn, &captured_live);

#ifdef _WIN32
    {
        WSADATA wsa;
        (void)WSAStartup(MAKEWORD(2, 2), &wsa);
    }
#endif

    for (i = 1; i < argc; i++) {
        if (strcmp(argv[i], "--version") == 0 || strcmp(argv[i], "-v") == 0) {
            fprintf(stdout, "%s\n", TIKU_BOOTSTRAP_VERSION);
            goto cleanup;
        } else if (strcmp(argv[i], "--help") == 0 || strcmp(argv[i], "-h") == 0) {
            print_usage();
            goto cleanup;
        } else if (strcmp(argv[i], "--entry") == 0 && i + 1 < argc) {
            entry_url = argv[++i];
        } else if (strcmp(argv[i], "--aux-device-sn") == 0 && i + 1 < argc) {
            const char *cli_sn = argv[++i];
            if (captured_sn[0] == '\0') {
                (void)tiku_aux_sn_normalize(cli_sn, captured_sn);
            }
        } else if (strcmp(argv[i], "--check-update") == 0 && i + 1 < argc) {
            update_origin = argv[++i];
        } else if (strcmp(argv[i], "--manifest-pubkey") == 0 && i + 1 < argc) {
            manifest_pubkey = argv[++i];
        } else if (strcmp(argv[i], "--self-test-minimize") == 0) {
            self_test_minimize = 1;
        } else {
            fprintf(stderr, "[TikuBootstrap] Unknown argument: %s\n", argv[i]);
            rc = TIKU_EXIT_USAGE;
            goto cleanup;
        }
    }

    if (self_test_minimize) {
        tiku_window_minimize_result_t wres;
        int ok = tiku_window_minimize_for_download(&wres);
        fprintf(stdout, "had_window=%d is_iconic=%d is_visible=%d ok=%d captured_sn=%s live=%d\n",
                wres.had_window, wres.is_iconic, wres.is_visible, ok,
                captured_sn[0] ? captured_sn : "none", captured_live);
        rc = ok ? TIKU_EXIT_OK : TIKU_EXIT_WINDOW_POLICY;
        goto cleanup;
    }

    if (update_origin) {
        rc = tiku_self_update_run(update_origin, manifest_pubkey);
        goto cleanup;
    }

    if (!entry_url || !entry_url[0]) {
        print_usage();
        rc = TIKU_EXIT_USAGE;
        goto cleanup;
    }

    rc = tiku_v2_run_entry(entry_url, captured_sn);

cleanup:
#ifdef _WIN32
    WSACleanup();
#endif
    return rc;
}
