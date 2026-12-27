#include <stdint.h>
#ifdef HOST_TEST
#include "firmware_update_host.h"
#else
#include "include/ch5xx.h"
#endif
#include "FirmwareGenerated.h"
#include "FirmwareConfig.h"
#include "FirmwareUpdateHid.h"

#define UPDATER_REPORT_SIZE FW_UPDATER_FEATURE_SIZE
#define UPDATER_PROTOCOL FW_UPDATER_PROTOCOL_VERSION

#define OP_INFO 1U
#define OP_BEGIN 2U
#define OP_DATA 3U
#define OP_COMMIT 4U
#define OP_CANCEL 5U

#define UPDATE_OK 0U
#define UPDATE_FRAME 1U
#define UPDATE_BUSY 2U
#define UPDATE_ORDER 3U
#define UPDATE_CONTENT 4U
#define UPDATE_FLASH_ERROR 5U
#define UPDATE_POWER 6U
#define UPDATE_CHIP 7U

#define SESSION_TIMEOUT_MS 30000U

static __xdata uint8_t updaterRequest[UPDATER_REPORT_SIZE];
static __xdata uint8_t updaterResponse[UPDATER_REPORT_SIZE];
static volatile uint8_t requestReady;
static uint8_t sessionActive;
static uint16_t sessionToken;
static uint16_t targetLength;
static uint16_t receivedBytes;
static uint16_t lastActivity;

#ifdef HOST_TEST
extern uint8_t firmwareUpdateHostChipId(void);
extern uint8_t firmwareUpdateHostReadByte(uint16_t address);
extern uint8_t firmwareUpdateHostWriteWord(uint16_t address, uint16_t word);
#define updaterChipId() firmwareUpdateHostChipId()
#define updaterReadByte(address) firmwareUpdateHostReadByte(address)
#define updaterWriteWord(address, word) firmwareUpdateHostWriteWord(address, word)
#else
#define updaterChipId() CHIP_ID
#define updaterReadByte(address) (*(volatile const __code uint8_t *)(address))

// CH552 manual 6.5: one even-addressed word at 5 V, CPU stalls during
// programming. The factory bootloader area and application code stay untouched.
static uint8_t updaterWriteWord(uint16_t address, uint16_t word) __critical {
    uint8_t status;
    SAFE_MOD = 0x55;
    SAFE_MOD = 0xaa;
    GLOBAL_CFG |= bCODE_WE;
    SAFE_MOD = 0;
    ROM_ADDR = address;
    ROM_DATA = word;
    status = ROM_STATUS;
    if (status & bROM_ADDR_OK) {
        ROM_CTRL = ROM_CMD_WRITE;
        status = ROM_STATUS;
    }
    SAFE_MOD = 0x55;
    SAFE_MOD = 0xaa;
    GLOBAL_CFG &= ~(bCODE_WE | bDATA_WE);
    SAFE_MOD = 0;
    return (status & (bROM_ADDR_OK | bROM_CMD_ERR)) == bROM_ADDR_OK;
}
#endif

static uint16_t readWord(uint16_t address)
{
    uint8_t low = updaterReadByte(address);
    return (uint16_t)low | ((uint16_t)updaterReadByte(address + 1U) << 8);
}

static uint8_t programWord(uint16_t address, uint16_t word)
{
    // BEGIN validates the padded record against the config slot; all callers
    // derive addresses from that bounded record length.
    if (readWord(address) == word) {
        return 1;
    }
    if (!updaterWriteWord(address, word)) {
        return 0;
    }
    return readWord(address) == word;
}

#if defined(__SDCC)
#pragma save
#pragma nooverlay
#endif

static void discardSession(void)
{
    sessionActive = 0;
    receivedBytes = 0;
}

void FirmwareUpdateHid_Reset(void)
{
    discardSession();
    requestReady = 0;
    updaterResponse[0] = UPDATE_OK;
    updaterResponse[7] = UPDATER_PROTOCOL;
}

void FirmwareUpdateHid_SetReport(const uint8_t *report)
{
    uint8_t i;
    for (i = 0; i < UPDATER_REPORT_SIZE; i++) {
        updaterRequest[i] = report[i];
    }
    requestReady = 1;
}

void FirmwareUpdateHid_GetReport(uint8_t *report)
{
    uint8_t i;
    for (i = 0; i < UPDATER_REPORT_SIZE; i++) {
        report[i] = updaterResponse[i];
    }
}

#if defined(__SDCC)
#pragma restore
#endif

uint8_t FirmwareUpdateHid_IsSessionActive(void)
{
    return sessionActive ? 1U : 0U;
}

static uint8_t handleRequest(const uint8_t *request, uint16_t now)
{
    uint8_t op = request[0];
    uint16_t token = (uint16_t)request[2] | ((uint16_t)request[3] << 8);

    if (updaterChipId() != 0x52U) {
        return UPDATE_CHIP;
    }
    if (op < OP_INFO || op > OP_CANCEL) {
        return UPDATE_FRAME;
    }
    if (op == OP_INFO) {
        return UPDATE_OK;
    }
    if (op == OP_BEGIN) {
        uint16_t length = (uint16_t)request[4] | ((uint16_t)request[5] << 8);
        if (sessionActive) {
            return UPDATE_BUSY;
        }
        if (!(request[6] & 1U)) {
            return UPDATE_POWER;
        }
        if (!token || length < FW_RECORD_HEADER_SIZE || (length & 3U) ||
            length > (uint16_t)(FW_RECORD_HEADER_SIZE + FW_MAX_COMMAND_BYTES)) {
            return UPDATE_CONTENT;
        }
        sessionActive = 1;
        sessionToken = token;
        targetLength = length;
        receivedBytes = 0;
        lastActivity = now;
        return UPDATE_OK;
    }
    if (!sessionActive || token != sessionToken) {
        return UPDATE_ORDER;
    }
    if (op == OP_CANCEL) {
        discardSession();
        return UPDATE_OK;
    }
    if (op == OP_COMMIT) {
        FirmwareRequest parsed;
        if (receivedBytes != targetLength) {
            discardSession();
            return UPDATE_ORDER;
        }
        if (!FirmwareConfig_ReadValid(&parsed)) {
            discardSession();
            return UPDATE_CONTENT;
        }
        discardSession();
        return UPDATE_OK;
    }
    if (op == OP_DATA) {
        uint16_t address;
        if (receivedBytes >= targetLength) {
            discardSession();
            return UPDATE_ORDER;
        }
        address = (uint16_t)(FW_CONFIG_ADDR + receivedBytes);
        if (!programWord(address, (uint16_t)request[4] | ((uint16_t)request[5] << 8)) ||
            !programWord((uint16_t)(address + 2U), (uint16_t)request[6] | ((uint16_t)request[7] << 8))) {
            discardSession();
            return UPDATE_FLASH_ERROR;
        }
        receivedBytes = (uint16_t)(receivedBytes + 4U);
        lastActivity = now;
        return UPDATE_OK;
    }
    return UPDATE_FRAME;
}

void FirmwareUpdateHid_Tick(uint16_t now)
{
    uint8_t status;

    if (sessionActive && (uint16_t)(now - lastActivity) >= SESSION_TIMEOUT_MS) {
        discardSession();
    }
    if (!requestReady) {
        return;
    }
    requestReady = 0;
    status = handleRequest(updaterRequest, now);
    updaterResponse[0] = status;
    updaterResponse[2] = updaterRequest[2];
    updaterResponse[3] = updaterRequest[3];
    updaterResponse[4] = (uint8_t)receivedBytes;
    updaterResponse[5] = (uint8_t)(receivedBytes >> 8);
    updaterResponse[6] = updaterRequest[0];
    updaterResponse[7] = UPDATER_PROTOCOL;
    // Publish the sequence last: a GET_FEATURE that sees the new sequence
    // observes the complete response, without disabling USB interrupts for
    // the whole flash operation.
    updaterResponse[1] = updaterRequest[1];
}
