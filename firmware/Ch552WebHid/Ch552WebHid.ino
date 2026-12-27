// CH55xDuino 0.0.26 / CH552 / 24 MHz internal / USER CODE 148B
#include "UsbHid.h"
#include "Firmware.h"

#if !defined(CH552) || USER_USB_RAM != 148 || F_CPU != 24000000L
#error Use tools/build.py or select CH552, internal 24 MHz and USER CODE 148B
#endif

static uint8_t reply_pending;

void setup() {
    firmware_start((uint16_t)millis());
    hid_init();
}

void loop() {
    uint16_t now = (uint16_t)millis();
    if (hid_take_reset()) {
        reply_pending = 0;
        firmware_discard();
    }
    firmware_tick(now);
    if (!hid_configured()) return;
    if (!reply_pending && hid_receive(packet)) {
        firmware_command(now);
        reply_pending = 1;
    }
    if (reply_pending && hid_send(packet)) reply_pending = 0;
}
