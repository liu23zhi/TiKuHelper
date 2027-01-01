#ifndef CH552_STORAGE_H
#define CH552_STORAGE_H

#include <stdint.h>
#include "Layout.h"

#ifdef HOST_TEST
#define __code
#define __xdata
#define __idata
extern uint8_t flash[0x4000];
extern uint8_t nv[128];
extern uint8_t chip_id_reg;
extern uint8_t fixture_word(uint16_t address, uint16_t value);
extern uint8_t fixture_byte(uint8_t pos, uint8_t value);
#define CHIP_ID chip_id_reg
#define ROM(addr) (flash + (addr))
#define data_read(pos) (nv[(pos)])
#define feed_wdog() do {} while (0)
#else
#include "include/ch5xx.h"
#define ROM(addr) ((const __code uint8_t *)(addr))
#define feed_wdog() do { WDOG_COUNT = 0; } while (0)

#ifndef COPIER_STUB
static uint8_t data_read(uint8_t pos) {
    ROM_ADDR_H = 0xC0;
    ROM_ADDR_L = (uint8_t)(pos << 1);
    ROM_CTRL = ROM_CMD_READ;
    return ROM_DATA_L;
}
#endif

static uint8_t flash_program(uint8_t enable) {
    uint8_t status;
    SAFE_MOD = 0x55;
    SAFE_MOD = 0xAA;
    GLOBAL_CFG |= enable;
    SAFE_MOD = 0;
    status = ROM_STATUS;
    if (status & bROM_ADDR_OK) {
        ROM_CTRL = ROM_CMD_WRITE;
        status = ROM_STATUS;
    }
    SAFE_MOD = 0x55;
    SAFE_MOD = 0xAA;
    GLOBAL_CFG &= (uint8_t)~(bCODE_WE | bDATA_WE);
    SAFE_MOD = 0;
    return (status & (bROM_ADDR_OK | bROM_CMD_ERR)) == bROM_ADDR_OK;
}
#endif

static uint16_t rom_word(uint16_t addr) {
#ifdef HOST_TEST
    return (uint16_t)flash[addr] | ((uint16_t)flash[addr + 1u] << 8);
#else
    return *(const __code uint16_t *)ROM(addr);
#endif
}

#ifndef COPIER_STUB
static uint8_t data_write(uint8_t pos, uint8_t value) {
    if (pos >= 128u || CHIP_ID != BOARD_CH552) return 0;
    if (data_read(pos) == value) return 1;
#ifdef HOST_TEST
    if (!fixture_byte(pos, value)) return 0;
#else
    ROM_ADDR_H = 0xC0;
    ROM_ADDR_L = (uint8_t)(pos << 1);
    ROM_DATA_L = value;
    if (!flash_program(bDATA_WE)) return 0;
#endif
    return data_read(pos) == value;
}
#endif

static uint8_t code_write_raw(uint16_t address, uint16_t value) {
    if (CHIP_ID != BOARD_CH552 || (address & 1u) || address >= FACTORY_ISP) return 0;
    if (rom_word(address) == value) return 1;
#ifdef HOST_TEST
    if (!fixture_word(address, value)) return 0;
#else
    ROM_ADDR = address;
    ROM_DATA = value;
    if (!flash_program(bCODE_WE)) return 0;
#endif
    return rom_word(address) == value;
}

#ifndef COPIER_STUB
static uint8_t code_write(uint16_t address, uint16_t value) {
#ifdef BOOT0
    if (address < ONLYA_BASE || address >= FACTORY_ISP) return 0;
#else
    if (address < CFG_BASE || address >= FACTORY_ISP) return 0;
#endif
    return code_write_raw(address, value);
}
#endif

static uint16_t crc16_val;

static void crc16_feed(uint8_t b) {
    uint8_t i;
    crc16_val ^= (uint16_t)b << 8;
    for (i = 8u; i; --i) {
        crc16_val = (uint16_t)((crc16_val << 1) ^ ((crc16_val & 0x8000u) ? 0x1021u : 0u));
    }
}

#if defined(BOOT0) || defined(COPIER_STUB)
static uint8_t flet_s1, flet_s2;

static void dual_digest_rom(uint16_t addr, uint16_t len) {
    const __code uint8_t *p = ROM(addr);
    crc16_val = 0xFFFFu;
    flet_s1 = 0xFFu;
    flet_s2 = 0xFFu;
    while (len--) {
        uint8_t b = *p++;
        crc16_feed(b);
        flet_s1 = (uint8_t)(flet_s1 + b);
        flet_s2 = (uint8_t)(flet_s2 + flet_s1);
        if (((uint8_t)len & 0x7Fu) == 0u) feed_wdog();
    }
}
#endif

#ifndef COPIER_STUB
static __idata uint8_t df_tmp[12];

static uint16_t df_u16(uint8_t off) {
    return (uint16_t)df_tmp[off] | ((uint16_t)df_tmp[off + 1u] << 8);
}

static uint16_t df_crc(void) {
    uint8_t i;
    crc16_val = 0xFFFFu;
    for (i = 1u; i < 10u; ++i) crc16_feed(df_tmp[i]);
    return crc16_val;
}

static uint8_t df_load(uint8_t addr) {
    uint8_t i;
    for (i = 0; i < 12u; ++i) df_tmp[i] = data_read((uint8_t)(addr + i));
    return df_tmp[0] == 0xA5u && df_u16(10u) == df_crc();
}

static uint8_t df_select_pair(uint8_t base) {
    uint8_t ok0 = df_load(base);
    uint16_t gen0 = ok0 ? df_u16(8u) : 0u;
    uint8_t chosen = 0xFFu;
    if (df_load((uint8_t)(base + DF_SLOT_SIZE))) {
        uint16_t delta = (uint16_t)(df_u16(8u) - gen0);
        if (ok0 && delta != 1u && delta != 0xFFFFu) return 0xFFu;
        if (!ok0 || delta == 1u) chosen = (uint8_t)(base + DF_SLOT_SIZE);
    } else if (!ok0) {
        return 0xFFu;
    }
    if (chosen == 0xFFu) {
        chosen = base;
        if (!df_load(base)) return 0xFFu;
    }
    return chosen;
}

static uint8_t df_commit_pair(uint8_t base, uint8_t cur_slot, uint16_t next_gen) {
    uint8_t i;
    uint8_t dest = (cur_slot == base) ? (uint8_t)(base + DF_SLOT_SIZE) : base;
    uint16_t c;
    df_tmp[8] = (uint8_t)next_gen;
    df_tmp[9] = (uint8_t)(next_gen >> 8);
    c = df_crc();
    df_tmp[10] = (uint8_t)c;
    df_tmp[11] = (uint8_t)(c >> 8);
    if (cur_slot == 0xFFu && !data_write((uint8_t)(base + DF_SLOT_SIZE), 0u)) return 0;
    if (!data_write(dest, 0u)) return 0;
    for (i = 1u; i < 12u; ++i) {
        if (!data_write((uint8_t)(dest + i), df_tmp[i])) return 0;
    }
    return data_write(dest, 0xA5u) && df_load(dest);
}
#endif

#endif
