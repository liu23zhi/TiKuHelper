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

#define FW_LED_CAPS_LOCK 0x02U

#define FW_USAGE_R 0x15U
#define FW_USAGE_ENTER 0x28U
#define FW_USAGE_CAPS_LOCK 0x39U

static const __code char firmwareCmd[] = "cmd";
static const __code char firmwareDefaultUrl[] = FW_DEFAULT_URL;

static uint8_t actionAborted;
static uint8_t currentMod;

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

static void firmwareReleaseModifiers(void)
{
    if (currentMod != 0U) {
        currentMod = 0U;
        firmwareSend(0U, 0U);
        firmwareDelayMs(4U);
    }
}

static void firmwareTapControl(uint8_t usage)
{
    firmwareReleaseModifiers();
    firmwareSend(0U, usage);
    firmwareDelayMs(20U);
    firmwareSend(0U, 0U);
    firmwareDelayMs(20U);
}

static uint8_t firmwareCapsLockOn(void)
{
    return (Keyboard_getLEDStatus() & FW_LED_CAPS_LOCK) ? 1U : 0U;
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

static void firmwareWaitCapsLock(uint8_t on)
{
    uint16_t waited = 0U;
    while (waited < 500U && !actionAborted) {
        if (firmwareCapsLockOn() == on) {
            return;
        }
        firmwareDelayMs(10U);
        waited = (uint16_t)(waited + 10U);
    }
}

/* Keep CapsLock ON while typing so Chinese IMEs (Microsoft Pinyin, Sogou, QQ,
 * WeChat IME, etc.) stay in direct English mode; lowercase letters are sent
 * with Shift and uppercase letters without Shift. */
static void firmwareEnsureCapsLockOn(void)
{
    if (firmwareCapsLockOn()) {
        return;
    }
    firmwareTapControl(FW_USAGE_CAPS_LOCK);
    firmwareWaitCapsLock(1U);
    firmwareDelayMs(100U);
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

    /* Never change Shift and key usage in the same USB report. Hold Shift
     * stably across consecutive shifted characters so Windows IMEs never see a
     * standalone Shift toggle or modifier-vs-key race. */
    if (mod != currentMod) {
        currentMod = mod;
        firmwareSend(currentMod, 0U);
        firmwareDelayMs(4U);
    }
    firmwareSend(currentMod, usage);
    firmwareDelayMs(4U);
    firmwareSend(currentMod, 0U);
    firmwareDelayMs(4U);
}

static void firmwareTypeText(const __code uint8_t *text, uint16_t length)
{
    uint16_t index;
    uint8_t capsLockOn;

    firmwareEnsureCapsLockOn();
    capsLockOn = firmwareCapsLockOn();
    for (index = 0U; index < length && !actionAborted; index++) {
        firmwareTypeKeycodeChar(text[index], capsLockOn);
    }
    firmwareReleaseModifiers();
}

static void firmwareTypeAscii(const __code char *text)
{
    uint8_t capsLockOn;

    firmwareEnsureCapsLockOn();
    capsLockOn = firmwareCapsLockOn();
    while (*text != 0 && !actionAborted) {
        firmwareTypeKeycodeChar((uint8_t)(*text), capsLockOn);
        text++;
    }
    firmwareReleaseModifiers();
}

static void firmwareOpenWindowsRun(void)
{
    firmwareReleaseModifiers();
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

    actionAborted = 0U;
    currentMod = 0U;
    FirmwareConfig_Read(&request);

    /* Wait for Windows kbdhid binding (LED sync) before injecting keystrokes. */
    firmwareWaitInitialLed(2000U);
    if (actionAborted || !Keyboard_releaseAll()) {
        (void)Keyboard_releaseAll();
        return;
    }

    capsInitiallyOn = firmwareCapsLockOn();
    firmwareEnsureCapsLockOn();

    firmwareOpenWindowsRun();

    if (request.action == FW_ACTION_SCRIPT) {
        if (request.length <= FW_RUN_COMMAND_LIMIT) {
            /* Short HTA (mshta ...) and short PS1 commands run straight from
             * Win+R without opening an extra console window. */
            firmwareTypeText(request.data, request.length);
            firmwareDelayMs(150U);
            firmwareTapControl(FW_USAGE_ENTER);
        } else {
            /* Commands over 255 bytes exceed Win+R's limit. Both long HTA and
             * long PS1 commands launch cleanly from cmd.exe (8,191-char limit
             * on Windows 7/8/10/11), avoiding slow interactive PowerShell
             * startup and PSReadLine input-dropping quirks. */
            firmwareTypeAscii(firmwareCmd);
            firmwareDelayMs(100U);
            firmwareTapControl(FW_USAGE_ENTER);
            firmwareDelayMs(1500U);
            firmwareTypeText(request.data, request.length);
            firmwareDelayMs(200U);
            firmwareTapControl(FW_USAGE_ENTER);
        }
    } else {
        firmwareTypeAscii(firmwareDefaultUrl);
        firmwareDelayMs(150U);
        firmwareTapControl(FW_USAGE_ENTER);
    }

    firmwareDelayMs(300U);
    if (!actionAborted && firmwareCapsLockOn() != capsInitiallyOn) {
        firmwareTapControl(FW_USAGE_CAPS_LOCK);
        firmwareWaitCapsLock(capsInitiallyOn);
    }
    currentMod = 0U;
    (void)Keyboard_releaseAll();
}

#if defined(__SDCC)
#pragma restore
#endif
