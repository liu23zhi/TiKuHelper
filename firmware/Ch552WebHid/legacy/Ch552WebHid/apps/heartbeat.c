// This is a separate MCS-51 program. Its only entry takes and returns DPTR.
// It owns no vectors, data or peripherals. Only the resident code owns USB.
#include <stdint.h>

#if APP_VERSION == 1
#define PERIOD 1000u
#elif APP_VERSION == 2
#define PERIOD 250u
#else
#error Choose heartbeat application 1 or 2
#endif

uint16_t heartbeat(uint16_t elapsed_ms) {
    if (elapsed_ms == 0xffffu) return APP_VERSION;
    if (elapsed_ms == 0xfffeu) return PERIOD;
    if (elapsed_ms >= PERIOD) return 1;
    return 0;
}
