#ifndef CH552_WEBHID_USB_H
#define CH552_WEBHID_USB_H

#include <stdint.h>

#ifdef __cplusplus
extern "C" {
#endif

void hid_init(void);
uint8_t hid_configured(void);
// Consume the session-change flag before polling. This leaves new data intact.
uint8_t hid_take_reset(void);
// Nonblocking. A successful call transfers one 32-byte report without an ID.
uint8_t hid_receive(__xdata uint8_t *report);
uint8_t hid_send(const __xdata uint8_t *report);
void USBInterrupt(void);

#ifdef __cplusplus
}
#endif
#endif
