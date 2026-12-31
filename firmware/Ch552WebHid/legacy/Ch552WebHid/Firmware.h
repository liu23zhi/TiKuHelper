#ifndef CH552_HEART_FIRMWARE_H
#define CH552_HEART_FIRMWARE_H

#include <stdint.h>

#ifdef HOST_TEST
#define RAM
#define CODE
#else
#define RAM __xdata
#define CODE __code
#endif

// In-place request/reply buffer. Only the main loop touches the updater.
extern RAM uint8_t packet[32];
void firmware_start(uint16_t now);
void firmware_tick(uint16_t now);
void firmware_command(uint16_t now);
void firmware_discard(void);

#endif
