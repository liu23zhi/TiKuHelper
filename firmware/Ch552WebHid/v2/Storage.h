#ifndef CH552_STORAGE_H
#define CH552_STORAGE_H

#include <stdint.h>
#include "Layout.h"
#ifdef HOST_TEST
#define __code
#define __xdata
extern uint8_t flash[0x4000], nv[128], chip;
extern uint8_t fixture_word(uint16_t address, uint16_t value);
extern uint8_t fixture_byte(uint8_t pos, uint8_t value);
#define CHIP_ID chip
#define ROM(addr) (flash + (addr))
#define data_read(pos) nv[(pos)]
#else
#include "include/ch5xx.h"
#define ROM(addr) ((const __code uint8_t *)(addr))
static uint8_t data_read(uint8_t pos) {
    ROM_ADDR_H = 0xc0;
    ROM_ADDR_L = pos << 1;
    ROM_CTRL = ROM_CMD_READ;
    return ROM_DATA_L;
}

// Both binaries poll USB with interrupts disabled. No caller leaves writes enabled.
static uint8_t program(uint8_t enable) {
    uint8_t status;
    SAFE_MOD = 0x55;
    SAFE_MOD = 0xaa;
    GLOBAL_CFG |= enable;
    SAFE_MOD = 0;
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

static uint8_t data_write(uint8_t pos, uint8_t value) {
    if (pos >= 128 || CHIP_ID != BOARD) return 0;
    if (data_read(pos) == value) return 1;
#ifdef HOST_TEST
    if (!fixture_byte(pos, value)) return 0;
#else
    ROM_ADDR_H = 0xc0;
    ROM_ADDR_L = pos << 1;
    ROM_DATA_L = value;
    if (!program(bDATA_WE)) return 0;
#endif
    return data_read(pos) == value;
}

static uint16_t word(uint16_t addr) {
#ifdef HOST_TEST
    return flash[addr] | ((uint16_t)flash[addr+1] << 8);
#else
    return *(const __code uint16_t *)ROM(addr);
#endif
}
static uint8_t code_write(uint16_t address, uint16_t value) {
    if (CHIP_ID != BOARD || (address & 1u)) return 0;
#ifdef BOOT0
    if (address < SYSTEM_BASE || address >= SETTINGS) return 0;
#else
    if (address < SETTINGS || address >= FACTORY_ISP) return 0;
#endif
    if (word(address) == value) return 1;
#ifdef HOST_TEST
    if (!fixture_word(address, value)) return 0;
#else
    ROM_ADDR = address;
    ROM_DATA = value;
    if (!program(bCODE_WE)) return 0;
#endif
    return word(address) == value;
}
#endif
