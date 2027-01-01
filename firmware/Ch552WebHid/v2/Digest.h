#ifndef CH552_V2_DIGEST_H
#define CH552_V2_DIGEST_H

#include <stdint.h>

#if !defined(__SDCC)
#ifndef __code
#define __code
#endif
#ifndef __xdata
#define __xdata
#endif
#endif

// One-shot SHA-256 of a bounded Code Flash region (up to 0x3000 bytes).
// Not reentrant. Callers must reject lengths outside their approved region.
extern __xdata uint8_t digest[32];
void image_digest(const __code uint8_t *data, uint16_t length);

#ifdef DIGEST_POLL
void digest_poll(void);
#endif

#endif
