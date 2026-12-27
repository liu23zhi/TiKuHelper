#ifndef FIRMWARE_UPDATE_HID_H
#define FIRMWARE_UPDATE_HID_H

#include <stdint.h>

void FirmwareUpdateHid_Reset(void);
void FirmwareUpdateHid_SetReport(const uint8_t *report);
void FirmwareUpdateHid_GetReport(uint8_t *report);
void FirmwareUpdateHid_Tick(uint16_t now);
uint8_t FirmwareUpdateHid_IsSessionActive(void);

#endif
