#include <stdint.h>
#include "include/ch5xx.h"
#include "FirmwareGenerated.h"
#include "FirmwareConfig.h"

#ifdef HOST_TEST
extern const uint8_t *firmwareConfigHostPointer(void);
#define FW_CONFIG_RECORD_PTR firmwareConfigHostPointer()
#else
#define FW_CONFIG_RECORD_PTR ((const __code uint8_t *)FW_CONFIG_ADDR)
#endif

static uint16_t crc16Update(uint16_t crc, uint8_t value)
{
    uint8_t bit;
    crc ^= ((uint16_t)value) << 8;
    for (bit = 0; bit < 8; bit++) {
        if (crc & 0x8000U) {
            crc = (uint16_t)((crc << 1) ^ 0x1021U);
        } else {
            crc = (uint16_t)(crc << 1);
        }
    }
    return crc;
}

static void firmwareConfigDefault(FirmwareRequest *request)
{
    request->action = FW_ACTION_URL;
    request->format = FW_FORMAT_URL;
    request->imeMode = FW_IME_MODE_DEFAULT;
    request->length = 0;
    request->data = (const __code uint8_t *)0;
}

static uint8_t firmwareConfigRead(FirmwareRequest *request)
{
    const __code uint8_t *record;
    uint16_t length;
    uint16_t storedCrc;
    uint16_t crc;
    uint16_t i;
    uint8_t action;
    uint8_t format;
    uint8_t imeMode;

    firmwareConfigDefault(request);
    record = FW_CONFIG_RECORD_PTR;

    if (record[0] != FW_RECORD_MAGIC_0 ||
        record[1] != FW_RECORD_MAGIC_1 ||
        record[2] != FW_RECORD_MAGIC_2 ||
        record[3] != FW_RECORD_MAGIC_3 ||
        record[4] != FW_RECORD_VERSION) {
        return 0;
    }

    action = record[5];
    format = record[6];
    imeMode = record[7];
    if (imeMode != FW_IME_MODE_ALT_CODE && imeMode != FW_IME_MODE_CAPS_LOCK) {
        return 0;
    }
    length = (uint16_t)record[8] | ((uint16_t)record[9] << 8);
    if (length > FW_MAX_COMMAND_BYTES) {
        return 0;
    }

    if (action == FW_ACTION_URL) {
        if (length != 0 || format != FW_FORMAT_URL) {
            return 0;
        }
    } else if (action == FW_ACTION_SCRIPT) {
        if (length == 0) {
            return 0;
        }
        if (format != FW_FORMAT_PS1 && format != FW_FORMAT_HTA) {
            return 0;
        }
    } else {
        return 0;
    }

    crc = 0xFFFFU;
    for (i = 0; i < 12; i++) {
        crc = crc16Update(crc, record[i]);
    }
    for (i = 0; i < length; i++) {
        uint8_t value = record[FW_RECORD_HEADER_SIZE + i];
        if (value < 0x20U || value > 0x7EU) {
            return 0;
        }
        crc = crc16Update(crc, value);
    }
    storedCrc = (uint16_t)record[12] | ((uint16_t)record[13] << 8);
    if (crc != storedCrc) {
        return 0;
    }

    request->action = action;
    request->format = format;
    request->imeMode = imeMode;
    request->length = length;
    request->data = record + FW_RECORD_HEADER_SIZE;
    return 1;
}

void FirmwareConfig_Read(FirmwareRequest *request)
{
    (void)firmwareConfigRead(request);
}

uint8_t FirmwareConfig_ReadValid(FirmwareRequest *request)
{
    return firmwareConfigRead(request);
}
