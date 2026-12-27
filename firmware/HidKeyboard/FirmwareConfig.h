#ifndef FIRMWARE_CONFIG_H
#define FIRMWARE_CONFIG_H

#include <stdint.h>
#include "include/ch5xx.h"

typedef struct {
    uint8_t action;
    uint8_t format;
    uint8_t imeMode;
    uint16_t length;
    const __code uint8_t *data;
} FirmwareRequest;

/* Reads and verifies the record reserved by the browser updater. Invalid or
 * missing records leave a safe URL action in request. */
void FirmwareConfig_Read(FirmwareRequest *request);

/* Reads and verifies the record and reports whether the stored record is valid. */
uint8_t FirmwareConfig_ReadValid(FirmwareRequest *request);

#endif
