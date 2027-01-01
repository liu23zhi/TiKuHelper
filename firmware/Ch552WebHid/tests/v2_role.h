// Host-only adapter for the two independent Runtime.c builds.
#ifndef CH552_V2_ROLE_H
#define CH552_V2_ROLE_H
#include <stdint.h>
#include "../v2/Layout.h"

typedef enum { STAY, START_APP, MAINTENANCE, REENUMERATE } Transition;
typedef struct {
    void (*start)(uint8_t force);
    Transition (*step)(uint8_t *frame); // NULL advances one 10 ms tick.
    uint8_t (*write_word)(uint16_t, uint16_t);
    const uint8_t *pin;
    const uint8_t *product;
} Role;

extern const Role boot, app;
#endif
