#ifndef FIRMWARE_UPDATE_HOST_H
#define FIRMWARE_UPDATE_HOST_H

#include <stdint.h>

#ifndef __code
#define __code
#endif
#ifndef __xdata
#define __xdata
#endif

uint8_t firmwareUpdateHostChipId(void);
uint8_t firmwareUpdateHostReadByte(uint16_t address);
uint8_t firmwareUpdateHostWriteWord(uint16_t address, uint16_t word);

#endif
