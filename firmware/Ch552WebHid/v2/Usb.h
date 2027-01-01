#ifndef CH552_V2_USB_H
#define CH552_V2_USB_H

#include <stdint.h>

// Populate before usb_init(). Both roles use the same stable physical identity.
extern __xdata uint8_t uid[4];
#ifndef BOOT0
// A complete USB UTF-16LE string descriptor, immutable while enumerated.
extern __xdata uint8_t product[66];
#endif

// Called from the main loop. DMA occupies the first 144 bytes of xRAM.
void usb_init(void);
void usb_poll(void);
uint8_t usb_reset(void);
uint8_t usb_receive(__xdata uint8_t *report);
uint8_t usb_send(const __xdata uint8_t *report);
uint8_t usb_idle(void);

#endif
