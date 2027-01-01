// Compile twice: -DHOST_TEST -DBOOT0 and -DHOST_TEST -DRELEASE=2.
// Keep all runtime statics private to their own image, even in the host test.
#include <string.h>
#include "v2_role.h"
#include "../v2/Runtime.c"

static Transition step(uint8_t *frame) {
    if (frame) {
        memcpy(pkt, frame, sizeof(pkt));
        command();
        memcpy(frame, pkt, sizeof(pkt));
    } else {
        tick();
    }
    switch (next) {
        case APP_RUN: return START_APP;
        case TO_BOOT: return MAINTENANCE;
        case RELOAD: return REENUMERATE;
        default: return STAY;
    }
}

#ifdef BOOT0
const Role boot = {start, step, code_write, approved_hash, NULL};
#else
const Role app = {start, step, code_write, NULL, product};
#endif
