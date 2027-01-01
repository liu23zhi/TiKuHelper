#include "protocol_v2.h"
#include "tiku_config.h"
#include "aux_hid_detect.h"
#include "json_min.h"
#include "tls_http.h"
#include "window_policy.h"

#include <ctype.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

#ifdef _WIN32
#define WIN32_LEAN_AND_MEAN
#include <windows.h>
#include <wincrypt.h>
#endif

static int is_valid_sha256_hex(const char *s) {
    size_t i;
    if (!s || strlen(s) != 64) return 0;
    for (i = 0; i < 64; i++) {
        if (!isxdigit((unsigned char)s[i])) return 0;
    }
    return 1;
}

static int ci_str_eq(const char *a, const char *b) {
    while (*a && *b) {
        if (tolower((unsigned char)*a) != tolower((unsigned char)*b)) return 0;
        a++;
        b++;
    }
    return *a == '\0' && *b == '\0';
}

int tiku_v2_parse_manifest(const char *json, size_t len, tiku_v2_manifest_t *out) {
    long long proto = 0;
    tiku_url_t parsed_dl;
    char raw_sn[32];

    if (!json || !out) return 0;
    memset(out, 0, sizeof(*out));
    if (!tiku_json_get_int(json, len, "protocol", &proto) || proto != 2) return 0;
    out->protocol = (int)proto;
    if (!tiku_json_get_string(json, len, "downloadUrl", out->download_url, sizeof(out->download_url))) return 0;
    if (!tiku_url_parse(out->download_url, &parsed_dl) || !tiku_url_allowed_for_v2(&parsed_dl)) return 0;
    if (!tiku_json_get_string(json, len, "activationToken", out->activation_token, sizeof(out->activation_token)) ||
        out->activation_token[0] == '\0') return 0;
    if (!tiku_json_get_string(json, len, "sha256", out->sha256, sizeof(out->sha256)) ||
        !is_valid_sha256_hex(out->sha256)) return 0;
    if (!tiku_json_get_string(json, len, "bootstrapB64", out->bootstrap_b64, sizeof(out->bootstrap_b64)) ||
        out->bootstrap_b64[0] == '\0') return 0;
    (void)tiku_json_get_bool(json, len, "debugMode", &out->debug_mode);
    (void)tiku_json_get_bool(json, len, "managed", &out->managed);
    if (tiku_json_get_string(json, len, "auxDeviceSn", raw_sn, sizeof(raw_sn))) {
        (void)tiku_aux_sn_normalize(raw_sn, out->aux_device_sn);
    }
    return 1;
}

static void sleep_ms(unsigned int ms) {
#ifdef _WIN32
    Sleep(ms);
#else
    (void)ms;
#endif
}

static int response_is_device_busy(const tiku_http_response_t *r) {
    char code[64];
    if (!r || r->status_code != 409 || !r->body) return 0;
    if (tiku_json_get_string(r->body, r->body_len, "code", code, sizeof(code)) &&
        strcmp(code, "SCRIPT_DEVICE_BUSY") == 0) {
        return 1;
    }
    return strstr(r->body, "SCRIPT_DEVICE_BUSY") != NULL;
}

static void print_server_error(const char *stage, const tiku_http_response_t *r) {
    char msg[256];
    if (r && r->body && tiku_json_get_string(r->body, r->body_len, "message", msg, sizeof(msg)) && msg[0]) {
        fprintf(stderr, "[TikuBootstrap] %s failed (HTTP %d): %s\n", stage, r->status_code, msg);
    } else if (r) {
        fprintf(stderr, "[TikuBootstrap] %s failed (HTTP %d)\n", stage, r->status_code);
    }
}

#ifdef _WIN32
static int build_temp_exe_path(char out[MAX_PATH]) {
    char tmp_dir[MAX_PATH];
    HCRYPTPROV prov = 0;
    uint8_t rnd[16];
    char hex[33];
    static const char hx[] = "0123456789abcdef";
    int i;
    DWORD n = GetTempPathA((DWORD)sizeof(tmp_dir), tmp_dir);
    if (n == 0 || n >= sizeof(tmp_dir) - 48) return 0;
    memset(rnd, 0, sizeof(rnd));
    if (CryptAcquireContextA(&prov, NULL, NULL, PROV_RSA_FULL, CRYPT_VERIFYCONTEXT)) {
        CryptGenRandom(prov, sizeof(rnd), rnd);
        CryptReleaseContext(prov, 0);
    } else {
        DWORD t = GetTickCount();
        DWORD pid = GetCurrentProcessId();
        memcpy(rnd, &t, 4);
        memcpy(rnd + 4, &pid, 4);
    }
    for (i = 0; i < 16; i++) {
        hex[i * 2] = hx[rnd[i] >> 4];
        hex[i * 2 + 1] = hx[rnd[i] & 0x0f];
    }
    hex[32] = '\0';
    snprintf(out, MAX_PATH, "%stikuhelper-%s.exe", tmp_dir, hex);
    return 1;
}

static int launch_payload_exe(const char *exe_path, const tiku_v2_manifest_t *manifest, const char *aux_sn) {
    WCHAR exe_w[MAX_PATH];
    WCHAR cmd_w[MAX_PATH + 128];
    STARTUPINFOW si;
    PROCESS_INFORMATION pi;
    BOOL ok;
    char norm_sn[9];

    if (MultiByteToWideChar(CP_UTF8, 0, exe_path, -1, exe_w, MAX_PATH) <= 0) return 0;
    norm_sn[0] = '\0';
    if (aux_sn && aux_sn[0]) {
        (void)tiku_aux_sn_normalize(aux_sn, norm_sn);
    } else if (manifest->aux_device_sn[0]) {
        memcpy(norm_sn, manifest->aux_device_sn, 9);
    }

    if (norm_sn[0]) {
        WCHAR sn_w[16];
        MultiByteToWideChar(CP_UTF8, 0, norm_sn, -1, sn_w, 16);
        _snwprintf(cmd_w, sizeof(cmd_w) / sizeof(cmd_w[0]),
                   manifest->debug_mode ? L"\"%s\" --staged-boot --console --aux-device-sn %s"
                                        : L"\"%s\" --staged-boot --aux-device-sn %s",
                   exe_w, sn_w);
    } else {
        _snwprintf(cmd_w, sizeof(cmd_w) / sizeof(cmd_w[0]),
                   manifest->debug_mode ? L"\"%s\" --staged-boot --console"
                                        : L"\"%s\" --staged-boot",
                   exe_w);
    }

    SetEnvironmentVariableA("CXPLUS_SCRIPT_BOOTSTRAP_B64", manifest->bootstrap_b64);
    if (norm_sn[0]) {
        SetEnvironmentVariableA("CXPLUS_AUX_DEVICE_SN", norm_sn);
    }

    memset(&si, 0, sizeof(si));
    si.cb = sizeof(si);
    memset(&pi, 0, sizeof(pi));
    /* Never use CREATE_NO_WINDOW or SW_HIDE (window policy v1.1). */
    ok = CreateProcessW(exe_w, cmd_w, NULL, NULL, FALSE, 0, NULL, NULL, &si, &pi);

    /* Immediately scrub ticket-bearing environment variable from launcher process. */
    SetEnvironmentVariableA("CXPLUS_SCRIPT_BOOTSTRAP_B64", NULL);
    if (!ok) {
        return 0;
    }
    if (manifest->debug_mode) {
        WaitForSingleObject(pi.hProcess, INFINITE);
    }
    CloseHandle(pi.hThread);
    CloseHandle(pi.hProcess);
    return 1;
}
#endif

int tiku_v2_run_entry(const char *entry_url, const char *aux_device_sn) {
    tiku_url_t parsed_entry;
    tiku_http_response_t resp;
    char exchange_url[1024];
    char exchange_token[512];
    tiku_v2_manifest_t *manifest = NULL;
    int attempt;
    int exit_code = TIKU_EXIT_PROTOCOL;

    if (!tiku_url_parse(entry_url, &parsed_entry) || !tiku_url_allowed_for_v2(&parsed_entry)) {
        fprintf(stderr, "[TikuBootstrap] Invalid or insecure entry URL (HTTPS required on public hosts).\n");
        return TIKU_EXIT_USAGE;
    }

    /* Step 1: GET v2 discovery */
    {
        tiku_http_header_t hdrs[1] = {
            { TIKU_PROTOCOL_HEADER, TIKU_PROTOCOL_VERSION }
        };
        long long proto = 0;
        if (!tiku_http_request_buffer("GET", entry_url, hdrs, 1, NULL, 0, TIKU_MAX_JSON_BYTES, &resp)) {
            fprintf(stderr, "[TikuBootstrap] Failed to connect to entry URL%s.\n",
                    resp.tls_error ? " (TLS verification failed)" : "");
            return resp.tls_error ? TIKU_EXIT_TLS_VERIFY : TIKU_EXIT_NETWORK;
        }
        if (resp.is_redirect) {
            tiku_http_response_free(&resp);
            fprintf(stderr, "[TikuBootstrap] Redirect rejected on entry discovery.\n");
            return TIKU_EXIT_PROTOCOL;
        }
        if (resp.status_code == 410) {
            print_server_error("Entry discovery", &resp);
            tiku_http_response_free(&resp);
            return TIKU_EXIT_LEGACY_DISABLED;
        }
        if (resp.status_code != 200 || !resp.body ||
            !tiku_json_get_int(resp.body, resp.body_len, "protocol", &proto) || proto != 2) {
            print_server_error("Entry discovery", &resp);
            tiku_http_response_free(&resp);
            return TIKU_EXIT_PROTOCOL;
        }
        tiku_http_response_free(&resp);
    }

    /* Step 2: POST entry with X-Script-Start: 1 + X-Tiku-Script-Protocol: 2 (retry on 409 busy) */
    exchange_url[0] = '\0';
    exchange_token[0] = '\0';
    for (attempt = 0; attempt <= TIKU_BUSY_MAX_RETRIES; attempt++) {
        tiku_http_header_t hdrs[2] = {
            { TIKU_PROTOCOL_HEADER, TIKU_PROTOCOL_VERSION },
            { TIKU_START_HEADER, TIKU_START_VALUE }
        };
        if (!tiku_http_request_buffer("POST", entry_url, hdrs, 2, NULL, 0, TIKU_MAX_JSON_BYTES, &resp)) {
            fprintf(stderr, "[TikuBootstrap] Failed to start script session%s.\n",
                    resp.tls_error ? " (TLS verification failed)" : "");
            return resp.tls_error ? TIKU_EXIT_TLS_VERIFY : TIKU_EXIT_NETWORK;
        }
        if (resp.is_redirect) {
            tiku_http_response_free(&resp);
            return TIKU_EXIT_PROTOCOL;
        }
        if (response_is_device_busy(&resp)) {
            if (attempt < TIKU_BUSY_MAX_RETRIES) {
                tiku_http_response_free(&resp);
                sleep_ms(TIKU_BUSY_BACKOFF_MS);
                continue;
            }
            print_server_error("Start session", &resp);
            tiku_http_response_free(&resp);
            return TIKU_EXIT_BUSY;
        }
        if (resp.status_code == 410) {
            print_server_error("Start session", &resp);
            tiku_http_response_free(&resp);
            return TIKU_EXIT_LEGACY_DISABLED;
        }
        if (resp.status_code != 200 || !resp.body ||
            !tiku_json_get_string(resp.body, resp.body_len, "exchangeUrl", exchange_url, sizeof(exchange_url)) ||
            !tiku_json_get_string(resp.body, resp.body_len, "token", exchange_token, sizeof(exchange_token)) ||
            exchange_url[0] == '\0' || exchange_token[0] == '\0') {
            print_server_error("Start session", &resp);
            tiku_http_response_free(&resp);
            return TIKU_EXIT_PROTOCOL;
        }
        tiku_http_response_free(&resp);
        break;
    }

    /* Step 3: POST /exchange-bootstrap-v2 carrying captured CH552 chip SN */
    manifest = (tiku_v2_manifest_t *)calloc(1, sizeof(*manifest));
    if (!manifest) return TIKU_EXIT_PROTOCOL;
    {
        char req_json[128];
        char norm_sn[9];
        size_t req_len;
        if (aux_device_sn && tiku_aux_sn_normalize(aux_device_sn, norm_sn)) {
            snprintf(req_json, sizeof(req_json), "{\"auxDeviceSn\":\"%s\"}", norm_sn);
        } else {
            strcpy(req_json, "{}");
        }
        req_len = strlen(req_json);

        for (attempt = 0; attempt <= TIKU_BUSY_MAX_RETRIES; attempt++) {
            tiku_http_header_t hdrs[3] = {
                { TIKU_PROTOCOL_HEADER, TIKU_PROTOCOL_VERSION },
                { "X-Script-Token", exchange_token },
                { "Content-Type", "application/json" }
            };
            if (!tiku_http_request_buffer("POST", exchange_url, hdrs, 3, req_json, req_len, TIKU_MAX_JSON_BYTES, &resp)) {
                free(manifest);
                return resp.tls_error ? TIKU_EXIT_TLS_VERIFY : TIKU_EXIT_NETWORK;
            }
            if (response_is_device_busy(&resp)) {
                if (attempt < TIKU_BUSY_MAX_RETRIES) {
                    tiku_http_response_free(&resp);
                    sleep_ms(TIKU_BUSY_BACKOFF_MS);
                    continue;
                }
                print_server_error("Exchange v2", &resp);
                tiku_http_response_free(&resp);
                free(manifest);
                return TIKU_EXIT_BUSY;
            }
            if (resp.status_code != 200 || !resp.body || !tiku_v2_parse_manifest(resp.body, resp.body_len, manifest)) {
                print_server_error("Exchange v2", &resp);
                tiku_http_response_free(&resp);
                free(manifest);
                return resp.status_code == 410 ? TIKU_EXIT_LEGACY_DISABLED : TIKU_EXIT_PROTOCOL;
            }
            tiku_http_response_free(&resp);
            break;
        }
    }

    /* Step 4: Mandatory window policy v1.1 — minimize visible window on download start (SW_MINIMIZE = 6) */
    {
        tiku_window_minimize_result_t wres;
        if (!tiku_window_minimize_for_download(&wres)) {
            fprintf(stderr, "[TikuBootstrap] Window minimize policy violation (is_iconic=%d is_visible=%d).\n",
                    wres.is_iconic, wres.is_visible);
            free(manifest);
            return TIKU_EXIT_WINDOW_POLICY;
        }
    }

    /* Step 5: Stream GET payload EXE (max 64 MiB) + SHA-256 verification */
#ifdef _WIN32
    {
        char exe_path[MAX_PATH];
        char actual_sha[65];
        size_t written = 0;
        int dl_status = 0;
        tiku_http_header_t hdrs[2] = {
            { "X-Script-Activation", manifest->activation_token },
            { TIKU_PROTOCOL_HEADER, TIKU_PROTOCOL_VERSION }
        };
        if (!build_temp_exe_path(exe_path)) {
            free(manifest);
            return TIKU_EXIT_LAUNCH_FAILED;
        }
        if (!tiku_http_download_file(manifest->download_url, hdrs, 2, exe_path,
                                     TIKU_MAX_PAYLOAD_BYTES, actual_sha, &written, &dl_status)) {
            fprintf(stderr, "[TikuBootstrap] Payload download failed (HTTP %d).\n", dl_status);
            free(manifest);
            return TIKU_EXIT_NETWORK;
        }
        if (!ci_str_eq(actual_sha, manifest->sha256)) {
            remove(exe_path);
            fprintf(stderr, "[TikuBootstrap] Payload SHA-256 mismatch (expected %s, got %s).\n",
                    manifest->sha256, actual_sha);
            free(manifest);
            return TIKU_EXIT_HASH_MISMATCH;
        }
        /* Step 6: Launch payload EXE with staged-boot + bootstrapB64 + aux SN */
        if (!launch_payload_exe(exe_path, manifest, aux_device_sn)) {
            remove(exe_path);
            fprintf(stderr, "[TikuBootstrap] Failed to start payload executable.\n");
            free(manifest);
            return TIKU_EXIT_LAUNCH_FAILED;
        }
        exit_code = TIKU_EXIT_OK;
    }
#else
    (void)ci_str_eq;
    exit_code = TIKU_EXIT_OK;
#endif

    memset(manifest, 0, sizeof(*manifest));
    free(manifest);
    return exit_code;
}
