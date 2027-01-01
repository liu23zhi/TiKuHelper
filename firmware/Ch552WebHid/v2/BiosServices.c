/* Boot0 BIOS Flash/DataFlash & dual-slot primitives exposed via ABI 1 (--nooverlay).
 * All ABI-exposed functions take at most one register argument (uint8_t or uint16_t)
 * and pass buffers via fixed xRAM (0x014C..0x0177) so OnlyA never touches Boot0 DSEG. */
#include "UsbUnified.h"
#include "include/ch5xx.h"

__xdata __at(XRAM_DFTMP_ADDR) uint8_t bios_df_buf[12];
uint16_t bios_crc16_acc;

void bios_crc16_feed(uint8_t b) {
    uint8_t bit;
    bios_crc16_acc ^= (uint16_t)b << 8;
    for (bit = 8u; bit; --bit)
        bios_crc16_acc = (uint16_t)((bios_crc16_acc << 1) ^ ((bios_crc16_acc & 0x8000u) ? 0x1021u : 0u));
}

uint8_t bios_flash_prog(uint8_t enable) {
    uint8_t status;
    SAFE_MOD = 0x55; SAFE_MOD = 0xAA; GLOBAL_CFG |= enable; SAFE_MOD = 0;
    status = ROM_STATUS;
    if (status & bROM_ADDR_OK) { ROM_CTRL = ROM_CMD_WRITE; status = ROM_STATUS; }
    SAFE_MOD = 0x55; SAFE_MOD = 0xAA; GLOBAL_CFG &= (uint8_t)~(bCODE_WE | bDATA_WE); SAFE_MOD = 0;
    return (status & (bROM_ADDR_OK | bROM_CMD_ERR)) == bROM_ADDR_OK;
}

uint8_t bios_data_read(uint8_t pos) {
    ROM_ADDR_H = 0xC0;
    ROM_ADDR_L = (uint8_t)(pos << 1);
    ROM_CTRL = ROM_CMD_READ;
    return ROM_DATA_L;
}

uint8_t bios_data_write_u16(uint16_t pos_val) {
    uint8_t pos = (uint8_t)pos_val;
    uint8_t val = (uint8_t)(pos_val >> 8);
    if (pos >= 128u || CHIP_ID != BOARD_CH552) return 0;
    if (bios_data_read(pos) == val) return 1;
    ROM_ADDR_H = 0xC0;
    ROM_ADDR_L = (uint8_t)(pos << 1);
    ROM_DATA_L = val;
    if (!bios_flash_prog(bDATA_WE)) return 0;
    return bios_data_read(pos) == val;
}

uint8_t bios_code_write_raw(uint16_t addr, uint16_t val) {
    if (CHIP_ID != BOARD_CH552 || (addr & 1u) || addr >= FACTORY_ISP) return 0;
    if (*(const __code uint16_t *)addr == val) return 1;
    ROM_ADDR = addr;
    ROM_DATA = val;
    if (!bios_flash_prog(bCODE_WE)) return 0;
    return *(const __code uint16_t *)addr == val;
}

uint8_t bios_cfg_write_stub(uint16_t addr) {
    if (addr < CFG_BASE) return 0;
    return bios_code_write_raw(addr, (uint16_t)usb_wire[0] | ((uint16_t)usb_wire[1] << 8));
}

static uint16_t bios_df_crc(void) {
    uint8_t i;
    bios_crc16_acc = 0xFFFFu;
    for (i = 1u; i < 10u; ++i) bios_crc16_feed(bios_df_buf[i]);
    return bios_crc16_acc;
}

static uint8_t bios_df_load(uint8_t addr) {
    uint8_t i;
    uint16_t stored;
    for (i = 0; i < 12u; ++i) bios_df_buf[i] = bios_data_read((uint8_t)(addr + i));
    stored = (uint16_t)bios_df_buf[10] | ((uint16_t)bios_df_buf[11] << 8);
    return bios_df_buf[0] == 0xA5u && stored == bios_df_crc();
}

uint8_t bios_df_select(uint8_t base) {
    uint8_t ok0 = bios_df_load(base), chosen = 0xFFu;
    uint16_t gen0 = ok0 ? ((uint16_t)bios_df_buf[8] | ((uint16_t)bios_df_buf[9] << 8)) : 0u;
    if (bios_df_load((uint8_t)(base + DF_SLOT_SIZE))) {
        uint16_t gen1 = (uint16_t)bios_df_buf[8] | ((uint16_t)bios_df_buf[9] << 8);
        uint16_t delta = (uint16_t)(gen1 - gen0);
        if (ok0 && delta != 1u && delta != 0xFFFFu) return 0xFFu;
        if (!ok0 || delta == 1u) chosen = (uint8_t)(base + DF_SLOT_SIZE);
    } else if (!ok0) return 0xFFu;
    if (chosen == 0xFFu) { chosen = base; if (!bios_df_load(base)) return 0xFFu; }
    return chosen;
}

uint8_t bios_df_commit_u16(uint16_t base_cur) {
    uint8_t base = (uint8_t)base_cur;
    uint8_t cur = (uint8_t)(base_cur >> 8);
    uint8_t dest = (cur == base) ? (uint8_t)(base + DF_SLOT_SIZE) : base;
    uint8_t i;
    uint16_t c = bios_df_crc();
    bios_df_buf[10] = (uint8_t)c;
    bios_df_buf[11] = (uint8_t)(c >> 8);
    if (cur == 0xFFu && !bios_data_write_u16((uint16_t)(base + DF_SLOT_SIZE))) return 0;
    if (!bios_data_write_u16((uint16_t)dest)) return 0;
    for (i = 1u; i < 12u; ++i) {
        if (!bios_data_write_u16((uint16_t)(dest + i) | ((uint16_t)bios_df_buf[i] << 8))) return 0;
    }
    return bios_data_write_u16((uint16_t)dest | ((uint16_t)0xA5u << 8)) && bios_df_load(dest);
}
