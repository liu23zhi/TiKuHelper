#include <stdint.h>
#include "include/ch5xx.h"
#include "USBHIDKeyboard.h"
#include "FirmwareGenerated.h"
#include "FirmwareConfig.h"
#include "FirmwareActions.h"

#if defined(__SDCC)
#pragma save
#endif

void delayMicroseconds(uint16_t us);

#define FW_LED_NUM_LOCK 0x01U
#define FW_LED_CAPS_LOCK 0x02U
#define FW_USAGE_NUM_LOCK 0x53U

static const __code char firmwareCmd[] = "cmd";
static const __code char firmwarePowerShell[] = "powershell";
static const __code char firmwareDefaultUrl[] = FW_DEFAULT_URL;
/* HID Keyboard/Keypad usages 0x59-0x62: keypad 1-9 and 0. */
static const __code uint8_t firmwareKeypadDigits[10] = {
    0x62U, 0x59U, 0x5AU, 0x5BU, 0x5CU, 0x5DU, 0x5EU, 0x5FU, 0x60U, 0x61U
};

static void firmwareDelayMs(uint16_t milliseconds)
{
    while (milliseconds > 0) {
        delayMicroseconds(1000);
        USB_CheckBootloader();
        milliseconds--;
    }
}

static void firmwareTap(uint8_t key)
{
    Keyboard_press(key);
    firmwareDelayMs(12);
    Keyboard_release(key);
    firmwareDelayMs(8);
}

static void firmwareTapUsage(uint8_t usage)
{
    Keyboard_pressUsage(usage);
    firmwareDelayMs(12);
    Keyboard_releaseUsage(usage);
    firmwareDelayMs(8);
}

static uint8_t firmwareLedStatus(void)
{
    return Keyboard_getLEDStatus();
}

static uint8_t firmwareCapsLockOn(void)
{
    return (firmwareLedStatus() & FW_LED_CAPS_LOCK) ? 1U : 0U;
}

static uint8_t firmwareNumLockOn(void)
{
    return (firmwareLedStatus() & FW_LED_NUM_LOCK) ? 1U : 0U;
}

static void firmwareWaitLed(uint8_t mask, uint8_t on, uint16_t timeoutMs)
{
    uint16_t waited = 0;

    while (waited < timeoutMs) {
        uint8_t value = firmwareLedStatus() & mask;
        if (value == (on ? mask : 0U)) {
            return;
        }
        firmwareDelayMs(10);
        waited = (uint16_t)(waited + 10U);
    }
}

/* CapsLock is a one-way Chinese->English switch in Microsoft Pinyin: pressing
 * it while caps is off enters English, and pressing it again only turns caps
 * off. Some other IMEs flip on every CapsLock press, so the web UI also offers
 * the input-method-independent Alt-code mode below. Call this again for each
 * text focus because the IME mode is remembered per window. */
static void firmwarePrepareCapsEnglish(void)
{
    if (firmwareCapsLockOn()) {
        firmwareTap(KEY_CAPS_LOCK);
        firmwareWaitLed(FW_LED_CAPS_LOCK, 0, 500);
        firmwareDelayMs(120);
    } else {
        firmwareTap(KEY_CAPS_LOCK);
        firmwareWaitLed(FW_LED_CAPS_LOCK, 1, 500);
        firmwareDelayMs(120);
        firmwareTap(KEY_CAPS_LOCK);
        firmwareWaitLed(FW_LED_CAPS_LOCK, 0, 500);
        firmwareDelayMs(120);
    }
}

static void firmwareTypeChar(uint8_t value, uint8_t capsLockOn)
{
    if (capsLockOn) {
        if (value >= (uint8_t)'a' && value <= (uint8_t)'z') {
            Keyboard_press(KEY_LEFT_SHIFT);
            firmwareDelayMs(12);
            firmwareTap(value);
            Keyboard_release(KEY_LEFT_SHIFT);
            firmwareDelayMs(8);
            return;
        }
        if (value >= (uint8_t)'A' && value <= (uint8_t)'Z') {
            value = (uint8_t)(value - (uint8_t)'A' + (uint8_t)'a');
        }
    }
    firmwareTap(value);
}

static void firmwareTypeText(const __code uint8_t *text, uint16_t length, uint8_t capsLockOn)
{
    uint16_t index;
    for (index = 0; index < length; index++) {
        firmwareTypeChar(text[index], capsLockOn);
    }
}

static void firmwareTypeAscii(const __code char *text, uint8_t capsLockOn)
{
    while (*text != 0) {
        firmwareTypeChar((uint8_t)(*text), capsLockOn);
        text++;
    }
}

/* Hold Alt, enter a zero-prefixed ANSI decimal code on the numeric keypad,
 * then release Alt. Windows generates the character independently of the
 * active input method. NumLock is prepared by firmwarePrepareTextInput. */
static void firmwareTypeAltCodeChar(uint8_t value)
{
    uint8_t rest;
    uint8_t digit;

    Keyboard_press(KEY_LEFT_ALT);
    firmwareDelayMs(20);
    firmwareTapUsage(firmwareKeypadDigits[0]);
    rest = value;
    if (rest >= 100U) {
        digit = (uint8_t)(rest / 100U);
        rest = (uint8_t)(rest - (uint16_t)digit * 100U);
        firmwareTapUsage(firmwareKeypadDigits[digit]);
    }
    if (rest >= 10U) {
        digit = (uint8_t)(rest / 10U);
        rest = (uint8_t)(rest - (uint16_t)digit * 10U);
        firmwareTapUsage(firmwareKeypadDigits[digit]);
    }
    firmwareTapUsage(firmwareKeypadDigits[rest]);
    firmwareDelayMs(20);
    Keyboard_release(KEY_LEFT_ALT);
    firmwareDelayMs(30);
}

static void firmwareTypeTextAlt(const __code uint8_t *text, uint16_t length)
{
    uint16_t index;
    for (index = 0; index < length; index++) {
        firmwareTypeAltCodeChar(text[index]);
    }
}

static void firmwareTypeAsciiAlt(const __code char *text)
{
    while (*text != 0) {
        firmwareTypeAltCodeChar((uint8_t)(*text));
        text++;
    }
}

static void firmwarePrepareTextInput(const FirmwareRequest *request)
{
    if (request->imeMode == FW_IME_MODE_ALT_CODE) {
        if (!firmwareNumLockOn()) {
            firmwareTapUsage(FW_USAGE_NUM_LOCK);
            firmwareWaitLed(FW_LED_NUM_LOCK, 1, 500);
        }
    } else {
        firmwarePrepareCapsEnglish();
    }
}

static void firmwareTypeTextForMode(const FirmwareRequest *request, const __code uint8_t *text, uint16_t length)
{
    if (request->imeMode == FW_IME_MODE_ALT_CODE) {
        firmwareTypeTextAlt(text, length);
    } else {
        firmwareTypeText(text, length, firmwareCapsLockOn());
    }
}

static void firmwareTypeAsciiForMode(const FirmwareRequest *request, const __code char *text)
{
    if (request->imeMode == FW_IME_MODE_ALT_CODE) {
        firmwareTypeAsciiAlt(text);
    } else {
        firmwareTypeAscii(text, firmwareCapsLockOn());
    }
}

static void firmwareRestoreCaps(uint8_t initiallyOn)
{
    if (firmwareCapsLockOn() != initiallyOn) {
        firmwareTap(KEY_CAPS_LOCK);
        firmwareWaitLed(FW_LED_CAPS_LOCK, initiallyOn, 500);
    }
}

static void firmwareRestoreNumLock(uint8_t initiallyOn)
{
    if (firmwareNumLockOn() != initiallyOn) {
        firmwareTapUsage(FW_USAGE_NUM_LOCK);
        firmwareWaitLed(FW_LED_NUM_LOCK, initiallyOn, 500);
    }
}

static void firmwareOpenWindowsRun(void)
{
    Keyboard_press(KEY_LEFT_GUI);
    firmwareDelayMs(20);
    Keyboard_press((uint8_t)'r');
    firmwareDelayMs(20);
    Keyboard_release((uint8_t)'r');
    firmwareDelayMs(20);
    Keyboard_release(KEY_LEFT_GUI);
    firmwareDelayMs(60);
}

void FirmwareActions_RunOnce(void)
{
    FirmwareRequest request;
    uint8_t capsInitiallyOn;
    uint8_t numLockInitiallyOn;

    FirmwareConfig_Read(&request);

    /* Leave the host time to finish binding the keyboard after enumeration. */
    firmwareDelayMs(1700);
    Keyboard_releaseAll();
    capsInitiallyOn = firmwareCapsLockOn();
    numLockInitiallyOn = firmwareNumLockOn();

    firmwareOpenWindowsRun();

    if (request.action == FW_ACTION_SCRIPT) {
        firmwareDelayMs(500);
        if (request.length <= FW_RUN_COMMAND_LIMIT) {
            /* HTA must run on Windows 7 even without PowerShell. Both command
             * forms fit in the Run box at this length. */
            firmwarePrepareTextInput(&request);
            firmwareTypeTextForMode(&request, request.data, request.length);
            firmwareDelayMs(250);
            firmwareTap(KEY_RETURN);
        } else {
            /* Win+R truncates longer input. HTA uses cmd so Windows 7 does not
             * depend on PowerShell; PS1 uses the PowerShell host it already
             * needs. Reapply the input-mode preparation after the new window
             * opens because the IME may remember a different state per window. */
            if (request.format == FW_FORMAT_HTA) {
                firmwarePrepareTextInput(&request);
                firmwareTypeAsciiForMode(&request, firmwareCmd);
                firmwareDelayMs(150);
                firmwareTap(KEY_RETURN);
                firmwareDelayMs(1500);
            } else {
                firmwarePrepareTextInput(&request);
                firmwareTypeAsciiForMode(&request, firmwarePowerShell);
                firmwareDelayMs(150);
                firmwareTap(KEY_RETURN);
                firmwareDelayMs(3000);
            }
            firmwarePrepareTextInput(&request);
            firmwareTypeTextForMode(&request, request.data, request.length);
            firmwareDelayMs(300);
            firmwareTap(KEY_RETURN);
        }
    } else {
        firmwareDelayMs(500);
        firmwarePrepareTextInput(&request);
        firmwareTypeAsciiForMode(&request, firmwareDefaultUrl);
        firmwareDelayMs(350);
        firmwareTap(KEY_RETURN);
    }

    firmwareDelayMs(500);
    if (request.imeMode == FW_IME_MODE_CAPS_LOCK) {
        firmwareRestoreCaps(capsInitiallyOn);
    } else {
        firmwareRestoreNumLock(numLockInitiallyOn);
    }
    Keyboard_releaseAll();
}

#if defined(__SDCC)
#pragma restore
#endif
