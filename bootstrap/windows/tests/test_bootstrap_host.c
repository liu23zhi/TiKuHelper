#include "aux_hid_detect.h"
#include "ed25519_verify.h"
#include "json_min.h"
#include "protocol_v2.h"
#include "self_update.h"
#include "tls_http.h"
#include "window_policy.h"

#include <assert.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

static void test_aux_sn(void) {
    char sn[9];
    assert(tiku_aux_sn_normalize("a1b2c3d4", sn) == 1 && strcmp(sn, "A1B2C3D4") == 0);
    assert(tiku_aux_sn_normalize("  1A2B3C4D \r\n", sn) == 1 && strcmp(sn, "1A2B3C4D") == 0);
    assert(tiku_aux_sn_normalize("00000000", sn) == 0);
    assert(tiku_aux_sn_normalize("FFFFFFFF", sn) == 0);
    assert(tiku_aux_sn_normalize("1234567", sn) == 0);
    assert(tiku_aux_sn_normalize("1234567G", sn) == 0);

    assert(tiku_aux_sn_extract_from_instance_id("USB\\VID_1209&PID_C55D\\9f8e7d6c", sn) == 1 &&
           strcmp(sn, "9F8E7D6C") == 0);
    assert(tiku_aux_sn_extract_from_instance_id("\\\\?\\hid#vid_1209&pid_c55d#1a2b3c4d#{4d1e55b2}", sn) == 1 &&
           strcmp(sn, "1A2B3C4D") == 0);
    assert(tiku_aux_sn_extract_from_instance_id("USB\\VID_1209&PID_9999\\9f8e7d6c", sn) == 0);
    assert(tiku_aux_sn_extract_from_instance_id("USB\\VID_1209&PID_C55D\\00000000", sn) == 0);
    printf("  [PASS] test_aux_sn\n");
}

static void test_json_min(void) {
    const char *doc = "{\"protocol\":2,\"managed\":true,\"debugMode\":false,"
                      "\"downloadUrl\":\"https:\\/\\/a.example.test\\/api\\/script-command\\/x\\/file\","
                      "\"nested\":{\"a\":[1,2,{\"b\":\"ok\"}]},\"auxDeviceSn\":\"1A2B3C4D\"}";
    long long iv = 0;
    int bv = -1;
    char s[256];
    const char *obj = NULL;
    size_t obj_len = 0;

    assert(tiku_json_get_int(doc, strlen(doc), "protocol", &iv) == 1 && iv == 2);
    assert(tiku_json_get_bool(doc, strlen(doc), "managed", &bv) == 1 && bv == 1);
    assert(tiku_json_get_bool(doc, strlen(doc), "debugMode", &bv) == 1 && bv == 0);
    assert(tiku_json_get_string(doc, strlen(doc), "downloadUrl", s, sizeof(s)) == 1 &&
           strcmp(s, "https://a.example.test/api/script-command/x/file") == 0);
    assert(tiku_json_get_string(doc, strlen(doc), "auxDeviceSn", s, sizeof(s)) == 1 &&
           strcmp(s, "1A2B3C4D") == 0);
    assert(tiku_json_get_object(doc, strlen(doc), "nested", &obj, &obj_len) == 1 && obj_len > 2);

    assert(tiku_json_escape_string("a\"b\\c\nd", s, sizeof(s)) == 1 &&
           strcmp(s, "a\\\"b\\\\c\\nd") == 0);
    printf("  [PASS] test_json_min\n");
}

static void test_url_and_private_host(void) {
    tiku_url_t u;
    assert(tiku_url_parse("https://console.example.test:8443/a/b", &u) == 1);
    assert(u.is_https == 1 && u.port == 8443 && strcmp(u.host, "console.example.test") == 0 &&
           strcmp(u.host_header, "console.example.test:8443") == 0 && strcmp(u.path, "/a/b") == 0);
    assert(tiku_url_allowed_for_v2(&u) == 1);

    assert(tiku_url_parse("http://console.example.test/a", &u) == 1);
    assert(tiku_url_allowed_for_v2(&u) == 0); /* public HTTP strictly rejected */

    assert(tiku_url_parse("http://127.0.0.1:8060/uuid", &u) == 1 && tiku_url_allowed_for_v2(&u) == 1);
    assert(tiku_url_parse("http://localhost:8680/uuid", &u) == 1 && tiku_url_allowed_for_v2(&u) == 1);
    assert(tiku_url_parse("http://192.168.1.8:8680/uuid", &u) == 1 && tiku_url_allowed_for_v2(&u) == 1);
    assert(tiku_url_parse("http://[fd00::8]:8060/uuid", &u) == 1 && tiku_url_allowed_for_v2(&u) == 1);
    assert(tiku_url_parse("http://172.15.0.1/x", &u) == 1 && tiku_url_allowed_for_v2(&u) == 0);
    assert(tiku_url_parse("https://user:pass@example.test/x", &u) == 0);
    assert(tiku_url_parse("ftp://example.test/x", &u) == 0);
    printf("  [PASS] test_url_and_private_host\n");
}

static void test_sha256_and_spki_pin(void) {
    tiku_sha256_ctx_t ctx;
    uint8_t digest[32];
    char hex[65];

    /* NIST FIPS 180-4 test vector for "abc" */
    tiku_sha256_init(&ctx);
    tiku_sha256_update(&ctx, (const uint8_t *)"abc", 3);
    tiku_sha256_final(&ctx, digest);
    tiku_sha256_hex(digest, hex);
    assert(strcmp(hex, "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad") == 0);

    /* Dual SPKI pin rotation: match primary, match backup, reject wrong pin */
    assert(tiku_spki_pin_matches(digest, "", "") == 1);
    assert(tiku_spki_pin_matches(digest, hex, "0000000000000000000000000000000000000000000000000000000000000000") == 1);
    assert(tiku_spki_pin_matches(digest, "0000000000000000000000000000000000000000000000000000000000000000", hex) == 1);
    assert(tiku_spki_pin_matches(digest, "1111111111111111111111111111111111111111111111111111111111111111",
                                 "2222222222222222222222222222222222222222222222222222222222222222") == 0);
    printf("  [PASS] test_sha256_and_spki_pin\n");
}

static void test_http_head_parser(void) {
    const char *r1 = "HTTP/1.1 200 OK\r\nContent-Length: 42\r\n\r\nhello";
    const char *r2 = "HTTP/1.1 302 Found\r\nLocation: https://evil.test\r\nTransfer-Encoding: chunked\r\n\r\n";
    int status = 0, chunked = 0;
    int64_t cl = -1;
    size_t hlen = tiku_http_parse_response_head(r1, strlen(r1), &status, &chunked, &cl);
    assert(hlen > 0 && status == 200 && chunked == 0 && cl == 42);
    hlen = tiku_http_parse_response_head(r2, strlen(r2), &status, &chunked, &cl);
    assert(hlen > 0 && status == 302 && chunked == 1 && cl == -1);
    printf("  [PASS] test_http_head_parser\n");
}

static void test_ed25519_rfc8032(void) {
    /* RFC 8032 Section 7.1 TEST 1 (empty message) */
    const char *pk1_hex = "d75a980182b10ab7d54bfed3c964073a0ee172f3daa62325af021a68f707511a";
    const char *sig1_hex =
        "e5564300c360ac729086e2cc806e828a84877f1eb8e5d974d873e06522490155"
        "5fb8821590a33bacc61e39701cf9b46bd25bf5f0595bbe24655141438e7a100b";
    /* RFC 8032 Section 7.1 TEST 2 (1-byte message 0x72) */
    const char *pk2_hex = "3d4017c3e843895a92b70aa74d1b7ebc9c982ccf2ec4968cc0cd55f12af4660c";
    const char *sig2_hex =
        "92a009a9f0d4cab8720e820b5f642540a2b27b5416503f8fb3762223ebdb69da"
        "085ac1e43e15996e458f3613d0f11d8c387b2eaeb4302aeeb00d291612bb0c00";
    uint8_t pk[32], sig[64];
    uint8_t msg2[1] = { 0x72 };

    assert(tiku_hex_decode(pk1_hex, pk, 32) == 1);
    assert(tiku_hex_decode(sig1_hex, sig, 64) == 1);
    assert(tiku_ed25519_verify(sig, (const uint8_t *)"", 0, pk) == 1);
    /* Tamper 1 bit -> must reject */
    sig[0] ^= 0x01;
    assert(tiku_ed25519_verify(sig, (const uint8_t *)"", 0, pk) == 0);

    assert(tiku_hex_decode(pk2_hex, pk, 32) == 1);
    assert(tiku_hex_decode(sig2_hex, sig, 64) == 1);
    assert(tiku_ed25519_verify(sig, msg2, 1, pk) == 1);
    msg2[0] = 0x73;
    assert(tiku_ed25519_verify(sig, msg2, 1, pk) == 0);
    printf("  [PASS] test_ed25519_rfc8032\n");
}

static void test_manifest_and_semver(void) {
    const char *mjson =
        "{\"protocol\":2,\"downloadUrl\":\"https://tiku.example.test/api/script-command/a/file\","
        "\"activationToken\":\"act_tok_123\",\"sha256\":\"ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad\","
        "\"bootstrapB64\":\"eyJzZXR0aW5ncyI6e319\",\"debugMode\":false,\"managed\":true,\"auxDeviceSn\":\"1A2B3C4D\"}";
    tiku_v2_manifest_t m;
    assert(tiku_v2_parse_manifest(mjson, strlen(mjson), &m) == 1);
    assert(m.protocol == 2 && m.managed == 1 && m.debug_mode == 0 && strcmp(m.aux_device_sn, "1A2B3C4D") == 0);

    /* Reject public plaintext HTTP downloadUrl */
    const char *bad_http =
        "{\"protocol\":2,\"downloadUrl\":\"http://tiku.example.test/api/script-command/a/file\","
        "\"activationToken\":\"act\",\"sha256\":\"ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad\","
        "\"bootstrapB64\":\"e30=\"}";
    assert(tiku_v2_parse_manifest(bad_http, strlen(bad_http), &m) == 0);

    assert(tiku_semver_compare("1.0.0", "1.0.0") == 0);
    assert(tiku_semver_compare("1.0.1", "1.0.0") > 0);
    assert(tiku_semver_compare("1.2.0", "1.10.0") < 0);
    assert(tiku_semver_compare("2.0.0", "1.9.9") > 0);
    printf("  [PASS] test_manifest_and_semver\n");
}

int main(int argc, char **argv) {
    /* Optional CLI verification hook for cross-testing Node sign-manifest.mjs output */
    if (argc == 5 && strcmp(argv[1], "--verify-manifest-file") == 0) {
        const char *mpath = argv[2];
        const char *spath = argv[3];
        const char *pk_hex = argv[4];
        FILE *fm = fopen(mpath, "rb");
        FILE *fs = fopen(spath, "rb");
        char mbuf[65536], sbuf[512];
        size_t mlen, slen;
        uint8_t pk[32];
        tiku_update_manifest_t parsed;
        assert(fm && fs);
        mlen = fread(mbuf, 1, sizeof(mbuf) - 1, fm);
        slen = fread(sbuf, 1, sizeof(sbuf) - 1, fs);
        fclose(fm);
        fclose(fs);
        mbuf[mlen] = '\0';
        sbuf[slen] = '\0';
        assert(tiku_hex_decode(pk_hex, pk, 32) == 1);
        assert(tiku_self_update_verify_manifest(mbuf, mlen, sbuf, pk, "x64", &parsed) == 1);
        assert(strcmp(parsed.version, "1.2.3") == 0);
        printf("  [PASS] cross-verified Node.js Ed25519 signature in C (version=%s, url=%s)\n",
               parsed.version, parsed.arch_url_path);
        return 0;
    }

    printf("Running TikuBootstrap host unit tests...\n");
    test_aux_sn();
    test_json_min();
    test_url_and_private_host();
    test_sha256_and_spki_pin();
    test_http_head_parser();
    test_ed25519_rfc8032();
    test_manifest_and_semver();
    printf("All TikuBootstrap host unit tests PASSED.\n");
    return 0;
}
