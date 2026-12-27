#include <stdint.h>
#include "include/ch5xx.h"
#include "USBHIDKeyboard.h"
#include "FirmwareGenerated.h"
#include "FirmwareConfig.h"
#include "FirmwareActions.h"
#include "FirmwareUpdateHid.h"

#ifndef HOST_TEST
#include "USBhandler.h"
void delayMicroseconds(uint16_t us);
unsigned long millis(void);
#else
extern volatile uint8_t UsbConfig;
extern void firmwareActionsHostDelayMs(uint16_t ms);
extern uint16_t firmwareActionsHostMillis(void);
#endif

#if defined(__SDCC)
#pragma save
#endif

#define FW_LED_NUM_LOCK 0x01U
#define FW_LED_CAPS_LOCK 0x02U

#define FW_USAGE_R 0x15U
#define FW_USAGE_ENTER 0x28U
#define FW_USAGE_CAPS_LOCK 0x39U
#define FW_USAGE_NUM_LOCK 0x53U

static const __code char firmwareCmd[] = "cmd";
static const __code char firmwareDefaultUrl[] = FW_DEFAULT_URL;
/* HID Keyboard/Keypad usages 0x59-0x62: keypad 1-9 and 0. */
static const __code uint8_t firmwareKeypadDigits[10] = {
    0x62U, 0x59U, 0x5AU, 0x5BU, 0x5CU, 0x5DU, 0x5EU, 0x5FU, 0x60U, 0x61U
};

static uint8_t actionAborted;

static void firmwareCheckAbort(void)
{
    if (!UsbConfig || FirmwareUpdateHid_IsSessionActive()) {
        actionAborted = 1U;
    }
}

static void firmwareDelayMs(uint16_t milliseconds)
{
    while (milliseconds > 0U && !actionAborted) {
#ifdef HOST_TEST
        FirmwareUpdateHid_Tick(firmwareActionsHostMillis());
        firmwareCheckAbort();
        if (actionAborted) {
            return;
        }
        firmwareActionsHostDelayMs(1U);
#else
        FirmwareUpdateHid_Tick((uint16_t)millis());
        firmwareCheckAbort();
        if (actionAborted) {
            return;
        }
        delayMicroseconds(1000U);
#endif
        milliseconds--;
    }
}

static void firmwareSend(uint8_t modifiers, uint8_t usage)
{
    if (actionAborted) {
        return;
    }
    if (!Keyboard_sendReport(modifiers, usage)) {
        actionAborted = 1U;
    }
}

static void firmwareTapControl(uint8_t usage)
{
    firmwareSend(0U, usage);
    firmwareDelayMs(15U);
    firmwareSend(0U, 0U);
    firmwareDelayMs(15U);
}

static uint8_t firmwareLedOn(uint8_t mask)
{
    return (Keyboard_getLEDStatus() & mask) ? 1U : 0U;
}

static void firmwareWaitInitialLed(uint16_t timeoutMs)
{
    uint16_t waited = 0U;
    while (waited < timeoutMs && !actionAborted) {
        if (Keyboard_hasLEDStatus()) {
            firmwareDelayMs(300U);
            return;
        }
        firmwareDelayMs(10U);
        waited = (uint16_t)(waited + 10U);
    }
}

static void firmwareWaitLed(uint8_t mask, uint8_t on)
{
    uint16_t waited = 0U;
    while (waited < 500U && !actionAborted) {
        if (firmwareLedOn(mask) == on) {
            return;
        }
        firmwareDelayMs(10U);
        waited = (uint16_t)(waited + 10U);
    }
}

static void firmwareSetLed(uint8_t mask, uint8_t usage, uint8_t on)
{
    if (firmwareLedOn(mask) != on) {
        firmwareTapControl(usage);
        firmwareWaitLed(mask, on);
    }
}

/* CapsLock is a one-way Chinese->English switch in Microsoft Pinyin: pressing
 * it while caps is off enters English, and pressing it again only turns caps
 * off. Reapply per text focus because IME mode is tracked per window. */
static void firmwarePrepareCapsEnglish(void)
{
    if (!firmwareLedOn(FW_LED_CAPS_LOCK)) {
        firmwareTapControl(FW_USAGE_CAPS_LOCK);
        firmwareWaitLed(FW_LED_CAPS_LOCK, 1U);
        firmwareDelayMs(80U);
    }
    firmwareTapControl(FW_USAGE_CAPS_LOCK);
    firmwareWaitLed(FW_LED_CAPS_LOCK, 0U);
    firmwareDelayMs(80U);
}

static void firmwareTapAltDigit(uint8_t digit)
{
    firmwareSend(KEY_MOD_LALT, firmwareKeypadDigits[digit]);
    firmwareDelayMs(1U);
    firmwareSend(KEY_MOD_LALT, 0U);
    firmwareDelayMs(1U);
}

/* Hold Left Alt, enter a zero-prefixed ANSI decimal code on the numeric keypad,
 * then release Alt. Windows synthesizes the ASCII character independently of
 * the active input method on Windows 7, 8, 10, and 11. */
static void firmwareTypeAltCodeChar(uint8_t value)
{
    uint8_t rest = value;
    uint8_t tens = 0U;

    firmwareSend(KEY_MOD_LALT, 0U);
    firmwareDelayMs(3U);
    firmwareTapAltDigit(0U);
    /* Printable ASCII is 0x20-0x7E (32-126): hundreds is 1 when >= 100, and
     * tens is always emitted so 100-109 ('d'-'m') emit '0' instead of collapsing
     * to control codes 10-19. Subtraction avoids linking 16-bit division helpers. */
    if (rest >= 100U) {
        rest = (uint8_t)(rest - 100U);
        firmwareTapAltDigit(1U);
    }
    if (value >= 10U) {
        while (rest >= 10U) {
            rest = (uint8_t)(rest - 10U);
            tens++;
        }
        firmwareTapAltDigit(tens);
    }
    firmwareTapAltDigit(rest);
    firmwareSend(0U, 0U);
    firmwareDelayMs(4U);
}

static void firmwareTypeKeycodeChar(uint8_t value, uint8_t capsLockOn)
{
    uint8_t mod;
    uint8_t usage;

    if (!Keyboard_asciiToHid(value, &mod, &usage)) {
        return;
    }
    if (capsLockOn) {
        if (value >= (uint8_t)'a' && value <= (uint8_t)'z') {
            mod |= KEY_MOD_LSHIFT;
        } else if (value >= (uint8_t)'A' && value <= (uint8_t)'Z') {
            mod &= (uint8_t)~KEY_MOD_LSHIFT;
        }
    }

    if (mod != 0U) {
        /* Assert Shift one USB frame ahead of the key usage so VMs, RDP, and
         * Windows 7 hooks never miss the modifier transition. */
        firmwareSend(mod, 0U);
    }
    firmwareSend(mod, usage);
    firmwareDelayMs(2U);
    firmwareSend(0U, 0U);
    firmwareDelayMs(2U);
}

static void firmwareTypeByte(uint8_t imeMode, uint8_t value, uint8_t capsLockOn)
{
    if (imeMode == FW_IME_MODE_ALT_CODE) {
        firmwareTypeAltCodeChar(value);
    } else {
        firmwareTypeKeycodeChar(value, capsLockOn);
    }
}

static void firmwarePrepareWindowInput(uint8_t imeMode)
{
    if (imeMode == FW_IME_MODE_CAPS_LOCK) {
        firmwarePrepareCapsEnglish();
    } else if (!firmwareLedOn(FW_LED_NUM_LOCK)) {
        firmwareSetLed(FW_LED_NUM_LOCK, FW_USAGE_NUM_LOCK, 1U);
        firmwareDelayMs(60U);
    }
}

static void firmwareTypeText(uint8_t imeMode, const __code uint8_t *text, uint16_t length)
{
    uint16_t index;
    uint8_t capsLockOn = firmwareLedOn(FW_LED_CAPS_LOCK);

    for (index = 0U; index < length && !actionAborted; index++) {
        firmwareTypeByte(imeMode, text[index], capsLockOn);
    }
}

static void firmwareTypeAscii(uint8_t imeMode, const __code char *text)
{
    uint8_t capsLockOn = firmwareLedOn(FW_LED_CAPS_LOCK);

    while (*text != 0 && !actionAborted) {
        firmwareTypeByte(imeMode, (uint8_t)(*text), capsLockOn);
        text++;
    }
}

static void firmwareOpenWindowsRun(void)
{
    firmwareSend(KEY_MOD_LGUI, 0U);
    firmwareDelayMs(15U);
    firmwareSend(KEY_MOD_LGUI, FW_USAGE_R);
    firmwareDelayMs(25U);
    firmwareSend(KEY_MOD_LGUI, 0U);
    firmwareDelayMs(15U);
    firmwareSend(0U, 0U);
    firmwareDelayMs(600U);
}

void FirmwareActions_RunOnce(void)
{
    FirmwareRequest request;
    uint8_t capsInitiallyOn;
    uint8_t numLockInitiallyOn;

    actionAborted = 0U;
    FirmwareConfig_Read(&request);

    /* Wait for Windows kbdhid binding (LED sync) before injecting keystrokes. */
    firmwareWaitInitialLed(2000U);
    if (actionAborted || !Keyboard_releaseAll()) {
        (void)Keyboard_releaseAll();
        return;
    }

    capsInitiallyOn = firmwareLedOn(FW_LED_CAPS_LOCK);
    numLockInitiallyOn = firmwareLedOn(FW_LED_NUM_LOCK);

    /* NumLock is global on Windows; prepare it before Win+R so it never
     * disturbs Run-box selection or repeats across windows. */
    if (request.imeMode == FW_IME_MODE_ALT_CODE) {
        firmwarePrepareWindowInput(FW_IME_MODE_ALT_CODE);
    }

    firmwareOpenWindowsRun();

    if (request.action == FW_ACTION_SCRIPT) {
        if (request.length <= FW_RUN_COMMAND_LIMIT) {
            /* Short HTA (mshta ...) and short PS1 commands run straight from
             * Win+R without opening an extra console window. */
            firmwarePrepareWindowInput(request.imeMode);
            firmwareTypeText(request.imeMode, request.data, request.length);
            firmwareDelayMs(150U);
            firmwareTapControl(FW_USAGE_ENTER);
        } else {
            /* Commands over 255 bytes exceed Win+R's limit. Both long HTA and
             * long PS1 commands launch cleanly from cmd.exe (8,191-char limit
             * on Windows 7/8/10/11), avoiding slow interactive PowerShell
             * startup and PSReadLine input-dropping quirks. */
            firmwarePrepareWindowInput(request.imeMode);
            firmwareTypeAscii(request.imeMode, firmwareCmd);
            firmwareDelayMs(100U);
            firmwareTapControl(FW_USAGE_ENTER);
            firmwareDelayMs(1500U);
            firmwarePrepareWindowInput(request.imeMode);
            firmwareTypeText(request.imeMode, request.data, request.length);
            firmwareDelayMs(200U);
            firmwareTapControl(FW_USAGE_ENTER);
        }
    } else {
        firmwarePrepareWindowInput(request.imeMode);
        firmwareTypeAscii(request.imeMode, firmwareDefaultUrl);
        firmwareDelayMs(150U);
        firmwareTapControl(FW_USAGE_ENTER);
    }

    firmwareDelayMs(300U);
    if (!actionAborted) {
        if (request.imeMode == FW_IME_MODE_CAPS_LOCK) {
            firmwareSetLed(FW_LED_CAPS_LOCK, FW_USAGE_CAPS_LOCK, capsInitiallyOn);
        } else {
            firmwareSetLed(FW_LED_NUM_LOCK, FW_USAGE_NUM_LOCK, numLockInitiallyOn);
        }
    }
    (void)Keyboard_releaseAll();
}

#if defined(__SDCC)
#pragma restore
#endif
