// cc -std=c11 -O2 -Wall -Wextra -Werror tests/v2_digest.c -o build/digest
#include <assert.h>
#include <stdio.h>
#include <string.h>

#define DIGEST_POLL
#include "../v2/Digest.c"

static unsigned polls;

void digest_poll(void) {
    ++polls;
}

static void check(const uint8_t *input, uint16_t length, const char *expected) {
    char hex[65];
    polls = 0;
    image_digest(input, length);
    for (unsigned i = 0; i < sizeof digest; ++i)
        snprintf(hex + i * 2, 3, "%02x", (unsigned)digest[i]);
    assert(!strcmp(hex, expected));
    assert(polls == (length + 72u) / 64u);
}

int main(void) {
    // Standard SHA-256 examples from FIPS 180-4 / RFC 6234.
    const uint8_t message[] = "abcdbcdecdefdefgefghfghighijhijkijkljklmklmnlmnomnopnopq";
    check(message, 0, "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855");
    check(message, 3, "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad");
    check(message, sizeof message - 1, "248d6a61d20638b8e5c026930c3e6039a33ce45964ff2167f6ecedd419db06c1");

    // Independent hashlib.sha256 vectors for padding, block and length boundaries.
    static uint8_t pattern[0x3000];
    for (unsigned i = 0; i < sizeof pattern; ++i) pattern[i] = (uint8_t)(97 + i);
    check(pattern, 55, "64938487f49f7264a667a999c238a8bf78390f306bf1a4fc97c8110356fb593d");
    check(pattern, 56, "162fd87fdb5a2170cfd6c283b44c8c215beac66636d5d1a7b78e1fe546ba0bae");
    check(pattern, 64, "c071fb5b95d7560616f63c0a90d1d462b91f1c992a49cb60dcb85c7e07540e36");
    check(pattern, 65, "022821d21f2bc4a3dee9814a89260110613182980de6aa5d3b5b2f58e6b53da0");
    check(pattern, 0x15e0, "a92da12067f80d4aef4831eb7652895f02b5fa7dbf5c4b68d5b55cdee302bff8");
    check(pattern, 0x2000, "1104b7aa820c9a9e1530355d97b89064abd9a7bb97a78ea5057785c71259c212");
    check(pattern, 0x3000, "2535832db416d0d2cb96ea011d2d9db89e04e2878524a4fbd5983cd6adca1226");
    puts("SHA-256 vectors and per-block polling passed");
    return 0;
}
