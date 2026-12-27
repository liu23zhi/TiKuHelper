#include <stdint.h>
#include <stdbool.h>
#include "USBHIDKeyboard.h"

#ifndef HOST_TEST
#include "include/ch5xx.h"
#include "include/ch5xx_usb.h"
#include "USBconstant.h"
#include "USBhandler.h"
#include "FirmwareUpdateHid.h"
#else
#include "include/ch5xx.h"
#endif

#define SHIFT 0x80U
static const __code uint8_t _asciimap[128] =
{
	0x00,             // NUL
	0x00,             // SOH
	0x00,             // STX
	0x00,             // ETX
	0x00,             // EOT
	0x00,             // ENQ
	0x00,             // ACK
	0x00,             // BEL
	0x2a,			// BS	Backspace
	0x2b,			// TAB	Tab
	0x28,			// LF	Enter
	0x00,             // VT
	0x00,             // FF
	0x00,             // CR
	0x00,             // SO
	0x00,             // SI
	0x00,             // DEL
	0x00,             // DC1
	0x00,             // DC2
	0x00,             // DC3
	0x00,             // DC4
	0x00,             // NAK
	0x00,             // SYN
	0x00,             // ETB
	0x00,             // CAN
	0x00,             // EM
	0x00,             // SUB
	0x00,             // ESC
	0x00,             // FS
	0x00,             // GS
	0x00,             // RS
	0x00,             // US

	0x2c,		   //  ' '
	0x1e|SHIFT,	   // !
	0x34|SHIFT,	   // "
	0x20|SHIFT,    // #
	0x21|SHIFT,    // $
	0x22|SHIFT,    // %
	0x24|SHIFT,    // &
	0x34,          // '
	0x26|SHIFT,    // (
	0x27|SHIFT,    // )
	0x25|SHIFT,    // *
	0x2e|SHIFT,    // +
	0x36,          // ,
	0x2d,          // -
	0x37,          // .
	0x38,          // /
	0x27,          // 0
	0x1e,          // 1
	0x1f,          // 2
	0x20,          // 3
	0x21,          // 4
	0x22,          // 5
	0x23,          // 6
	0x24,          // 7
	0x25,          // 8
	0x26,          // 9
	0x33|SHIFT,      // :
	0x33,          // ;
	0x36|SHIFT,      // <
	0x2e,          // =
	0x37|SHIFT,      // >
	0x38|SHIFT,      // ?
	0x1f|SHIFT,      // @
	0x04|SHIFT,      // A
	0x05|SHIFT,      // B
	0x06|SHIFT,      // C
	0x07|SHIFT,      // D
	0x08|SHIFT,      // E
	0x09|SHIFT,      // F
	0x0a|SHIFT,      // G
	0x0b|SHIFT,      // H
	0x0c|SHIFT,      // I
	0x0d|SHIFT,      // J
	0x0e|SHIFT,      // K
	0x0f|SHIFT,      // L
	0x10|SHIFT,      // M
	0x11|SHIFT,      // N
	0x12|SHIFT,      // O
	0x13|SHIFT,      // P
	0x14|SHIFT,      // Q
	0x15|SHIFT,      // R
	0x16|SHIFT,      // S
	0x17|SHIFT,      // T
	0x18|SHIFT,      // U
	0x19|SHIFT,      // V
	0x1a|SHIFT,      // W
	0x1b|SHIFT,      // X
	0x1c|SHIFT,      // Y
	0x1d|SHIFT,      // Z
	0x2f,          // [
	0x31,          // bslash
	0x30,          // ]
	0x23|SHIFT,    // ^
	0x2d|SHIFT,    // _
	0x35,          // `
	0x04,          // a
	0x05,          // b
	0x06,          // c
	0x07,          // d
	0x08,          // e
	0x09,          // f
	0x0a,          // g
	0x0b,          // h
	0x0c,          // i
	0x0d,          // j
	0x0e,          // k
	0x0f,          // l
	0x10,          // m
	0x11,          // n
	0x12,          // o
	0x13,          // p
	0x14,          // q
	0x15,          // r
	0x16,          // s
	0x17,          // t
	0x18,          // u
	0x19,          // v
	0x1a,          // w
	0x1b,          // x
	0x1c,          // y
	0x1d,          // z
	0x2f|SHIFT,    // {
	0x31|SHIFT,    // |
	0x30|SHIFT,    // }
	0x35|SHIFT,    // ~
	0				// DEL
};

uint8_t Keyboard_asciiToHid(uint8_t ascii, uint8_t *modifiers, uint8_t *usage)
{
    uint8_t entry;
    if (ascii >= 128U) {
        return 0U;
    }
    entry = _asciimap[ascii];
    if (!entry) {
        return 0U;
    }
    *modifiers = (entry & SHIFT) ? KEY_MOD_LSHIFT : 0U;
    *usage = (uint8_t)(entry & 0x7FU);
    return 1U;
}

#ifndef HOST_TEST

extern __xdata __at (EP0_ADDR) uint8_t  Ep0Buffer[];
extern __xdata __at (EP1_ADDR) uint8_t  Ep1Buffer[];

static volatile __xdata uint8_t UpPoint1_Busy = 0;
static volatile __xdata uint8_t KeyboardLedStatus = 0;
static volatile __xdata uint8_t KeyboardLedReceived = 0;

static __xdata uint8_t HIDKey[8] = {0, 0, 0, 0, 0, 0, 0, 0};

void delayMicroseconds(uint16_t us);
unsigned long millis(void);

#if defined(__SDCC)
#pragma save
#pragma nooverlay
#endif

void Keyboard_setLEDStatus(uint8_t leds)
{
    KeyboardLedStatus = leds;
    KeyboardLedReceived = 1U;
}

void Keyboard_copyLastReport(uint8_t *dst)
{
    uint8_t i;
    for (i = 0; i < 8U; i++) {
        dst[i] = HIDKey[i];
    }
}

void Keyboard_resetPipe(void)
{
    UpPoint1_Busy = 0;
    UEP1_T_LEN = 0;
    UEP1_CTRL = bUEP_AUTO_TOG | UEP_T_RES_NAK | UEP_R_RES_ACK;
}

void Keyboard_resetState(void)
{
    Keyboard_resetPipe();
    KeyboardLedStatus = 0;
    KeyboardLedReceived = 0;
}

void USB_EP1_IN(void)
{
    UEP1_T_LEN = 0;
    UEP1_CTRL = (UEP1_CTRL & ~MASK_UEP_T_RES) | UEP_T_RES_NAK;
    UpPoint1_Busy = 0;
}

void USB_EP1_OUT(void)
{
    if (U_TOG_OK && USB_RX_LEN >= 1U) {
        Keyboard_setLEDStatus(Ep1Buffer[0]);
    }
}

#if defined(__SDCC)
#pragma restore
#endif

void USBInit(void)
{
    uint8_t i;
    for (i = 0; i < 128U; i++) {
        Ep1Buffer[i] = 0;
    }
    for (i = 0; i < 8U; i++) {
        HIDKey[i] = 0;
    }
    UpPoint1_Busy = 0;
    KeyboardLedStatus = 0;
    KeyboardLedReceived = 0;
    USBDeviceCfg();
    USBDeviceEndPointCfg();
    USBDeviceIntCfg();
    UEP0_T_LEN = 0;
    UEP1_T_LEN = 0;
    UEP2_T_LEN = 0;
}

static uint8_t waitEp1Idle(uint16_t timeoutMs, uint8_t allowDuringUpdate)
{
    uint16_t waitedMs = 0;
    while (UpPoint1_Busy) {
        uint8_t slice;
        if (!UsbConfig) {
            return 0U;
        }
        if (!allowDuringUpdate && FirmwareUpdateHid_IsSessionActive()) {
            return 0U;
        }
        FirmwareUpdateHid_Tick((uint16_t)millis());
        for (slice = 0; slice < 20U; slice++) {
            if (!UpPoint1_Busy) {
                return 1U;
            }
            delayMicroseconds(50);
        }
        waitedMs++;
        if (waitedMs >= timeoutMs) {
            return 0U;
        }
    }
    if (!UsbConfig) {
        return 0U;
    }
    if (!allowDuringUpdate && FirmwareUpdateHid_IsSessionActive()) {
        return 0U;
    }
    return 1U;
}

static uint8_t sendHidKeyBuffer(uint8_t allowDuringUpdate)
{
    uint8_t armed = 0U;

    if (!waitEp1Idle(200U, allowDuringUpdate)) {
        return 0U;
    }
    __critical {
        if (UsbConfig && !UpPoint1_Busy) {
            uint8_t i;
            for (i = 0; i < 8U; i++) {
                Ep1Buffer[64U + i] = HIDKey[i];
            }
            UEP1_T_LEN = 8U;
            UpPoint1_Busy = 1U;
            UEP1_CTRL = (UEP1_CTRL & ~MASK_UEP_T_RES) | UEP_T_RES_ACK;
            armed = 1U;
        }
    }
    if (!armed) {
        return 0U;
    }
    return waitEp1Idle(200U, allowDuringUpdate);
}

uint8_t Keyboard_sendReport(uint8_t modifiers, uint8_t usage)
{
    uint8_t i;
    HIDKey[0] = modifiers;
    HIDKey[1] = 0U;
    HIDKey[2] = usage;
    for (i = 3U; i < 8U; i++) {
        HIDKey[i] = 0U;
    }
    return sendHidKeyBuffer(0U);
}

uint8_t Keyboard_releaseAll(void)
{
    uint8_t i;
    for (i = 0; i < 8U; i++) {
        HIDKey[i] = 0U;
    }
    return sendHidKeyBuffer(1U);
}

uint8_t Keyboard_getLEDStatus(void)
{
    return KeyboardLedStatus;
}

uint8_t Keyboard_hasLEDStatus(void)
{
    return KeyboardLedReceived;
}

#endif
