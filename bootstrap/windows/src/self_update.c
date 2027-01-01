#include "self_update.h"
#include "tiku_config.h"
#include "ed25519_verify.h"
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
#endif

static int parse_semver(const char *s, int parts[3]) {
    int i;
    const char *p = s;
    if (!s || !s[0]) return 0;
    if (*p == 'v' || *p == 'V') p++;
    for (i = 0; i < 3; i++) {
        long val = 0;
        if (!isdigit((unsigned char)*p)) return 0;
        while (isdigit((unsigned char)*p)) {
            val = val * 10 + (*p - '0');
            if (val > 999999) return 0;
            p++;
        }
        parts[i] = (int)val;
        if (i < 2) {
            if (*p != '.') return 0;
            p++;
        }
    }
    return *p == '\0' || *p == '-' || *p == '+';
}

int tiku_semver_compare(const char *a, const char *b) {
    int pa[3] = {0, 0, 0}, pb[3] = {0, 0, 0};
    int i;
    if (!parse_semver(a, pa) || !parse_semver(b, pb)) {
        return strcmp(a ? a : "", b ? b : "");
    }
    for (i = 0; i < 3; i++) {
        if (pa[i] != pb[i]) return pa[i] < pb[i] ? -1 : 1;
    }
    return 0;
}

int tiku_self_update_verify_manifest(
    const char *manifest_json,
    size_t manifest_len,
    const char *sig_base64,
    const uint8_t pubkey[32],
    const char *arch,
    tiku_update_manifest_t *out
) {
    uint8_t sig[64];
    const char *arch_obj = NULL;
    size_t arch_len = 0;

    if (!manifest_json || manifest_len == 0 || !sig_base64 || !pubkey || !arch || !out) return 0;
    memset(out, 0, sizeof(*out));
    if (tiku_base64_decode(sig_base64, sig, sizeof(sig)) != 64) return 0;
    if (!tiku_ed25519_verify(sig, (const uint8_t *)manifest_json, manifest_len, pubkey)) return 0;

    if (!tiku_json_get_string(manifest_json, manifest_len, "version", out->version, sizeof(out->version)) ||
        out->version[0] == '\0') return 0;
    (void)tiku_json_get_string(manifest_json, manifest_len, "minVersion", out->min_version, sizeof(out->min_version));

    if (!tiku_json_get_object(manifest_json, manifest_len, arch, &arch_obj, &arch_len)) return 0;
    if (!tiku_json_get_string(arch_obj, arch_len, "urlPath", out->arch_url_path, sizeof(out->arch_url_path)) ||
        out->arch_url_path[0] != '/') return 0;
    if (!tiku_json_get_string(arch_obj, arch_len, "sha256", out->arch_sha256, sizeof(out->arch_sha256)) ||
        strlen(out->arch_sha256) != 64) return 0;
    return 1;
}

int tiku_self_update_run(const char *origin, const char *pubkey_hex) {
    tiku_url_t parsed;
    uint8_t pubkey[32];
    char manifest_url[512];
    char sig_url[512];
    char dl_url[768];
    tiku_http_response_t mresp, sresp;
    tiku_update_manifest_t parsed_m;
#if defined(_WIN64) || defined(__x86_64__) || defined(__aarch64__)
    const char *arch = "x64";
#else
    const char *arch = "x86";
#endif

    if (!origin || !tiku_url_parse(origin, &parsed) || !tiku_url_allowed_for_v2(&parsed)) {
        fprintf(stderr, "[TikuBootstrap] Self-update requires a valid HTTPS origin.\n");
        return TIKU_EXIT_UPDATE_FAILED;
    }
    if (!pubkey_hex || !pubkey_hex[0]) {
        pubkey_hex = TIKU_MANIFEST_ED25519_PUBKEY_HEX;
    }
    if (!tiku_hex_decode(pubkey_hex, pubkey, 32)) {
        fprintf(stderr, "[TikuBootstrap] Self-update Ed25519 public key is not configured.\n");
        return TIKU_EXIT_UPDATE_FAILED;
    }

    snprintf(manifest_url, sizeof(manifest_url), "%s://%s/downloads/tiku-bootstrap/windows/manifest.json",
             parsed.scheme, parsed.host_header);
    snprintf(sig_url, sizeof(sig_url), "%s://%s/downloads/tiku-bootstrap/windows/manifest.json.sig",
             parsed.scheme, parsed.host_header);

    if (!tiku_http_request_buffer("GET", manifest_url, NULL, 0, NULL, 0, 65536, &mresp) ||
        mresp.is_redirect || mresp.status_code != 200 || !mresp.body) {
        tiku_http_response_free(&mresp);
        return TIKU_EXIT_UPDATE_FAILED;
    }
    if (!tiku_http_request_buffer("GET", sig_url, NULL, 0, NULL, 0, 1024, &sresp) ||
        sresp.is_redirect || sresp.status_code != 200 || !sresp.body) {
        tiku_http_response_free(&mresp);
        tiku_http_response_free(&sresp);
        return TIKU_EXIT_UPDATE_FAILED;
    }

    if (!tiku_self_update_verify_manifest(mresp.body, mresp.body_len, sresp.body, pubkey, arch, &parsed_m)) {
        fprintf(stderr, "[TikuBootstrap] Self-update manifest Ed25519 signature verification failed.\n");
        tiku_http_response_free(&mresp);
        tiku_http_response_free(&sresp);
        return TIKU_EXIT_UPDATE_FAILED;
    }
    tiku_http_response_free(&mresp);
    tiku_http_response_free(&sresp);

    if (tiku_semver_compare(parsed_m.version, TIKU_BOOTSTRAP_VERSION) <= 0) {
        fprintf(stdout, "[TikuBootstrap] Already up-to-date (%s).\n", TIKU_BOOTSTRAP_VERSION);
        return TIKU_EXIT_OK;
    }

    /* Mandatory window policy v1.1: minimize before self-update download starts */
    {
        tiku_window_minimize_result_t wres;
        if (!tiku_window_minimize_for_download(&wres)) {
            return TIKU_EXIT_WINDOW_POLICY;
        }
    }

    snprintf(dl_url, sizeof(dl_url), "%s://%s%s", parsed.scheme, parsed.host_header, parsed_m.arch_url_path);

#ifdef _WIN32
    {
        char self_path[MAX_PATH];
        char new_path[MAX_PATH + 8];
        char old_path[MAX_PATH + 8];
        char actual_sha[65];
        size_t written = 0;
        int status = 0;

        if (GetModuleFileNameA(NULL, self_path, MAX_PATH) == 0) return TIKU_EXIT_UPDATE_FAILED;
        snprintf(new_path, sizeof(new_path), "%s.new", self_path);
        snprintf(old_path, sizeof(old_path), "%s.old", self_path);

        if (!tiku_http_download_file(dl_url, NULL, 0, new_path, 32UL * 1024UL * 1024UL,
                                     actual_sha, &written, &status)) {
            return TIKU_EXIT_UPDATE_FAILED;
        }
        if (_stricmp(actual_sha, parsed_m.arch_sha256) != 0) {
            remove(new_path);
            fprintf(stderr, "[TikuBootstrap] Self-update binary SHA-256 mismatch.\n");
            return TIKU_EXIT_HASH_MISMATCH;
        }
        /* Atomic swap with rollback on Windows (running exe can be renamed to .old) */
        DeleteFileA(old_path);
        if (!MoveFileExA(self_path, old_path, MOVEFILE_REPLACE_EXISTING)) {
            remove(new_path);
            return TIKU_EXIT_UPDATE_FAILED;
        }
        if (!MoveFileExA(new_path, self_path, MOVEFILE_REPLACE_EXISTING)) {
            /* Roll back immediately */
            MoveFileExA(old_path, self_path, MOVEFILE_REPLACE_EXISTING);
            remove(new_path);
            return TIKU_EXIT_UPDATE_FAILED;
        }
        fprintf(stdout, "[TikuBootstrap] Updated to %s.\n", parsed_m.version);
    }
#else
    (void)dl_url;
#endif
    return TIKU_EXIT_OK;
}
