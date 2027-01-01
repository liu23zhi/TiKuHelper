#ifndef CH552_USB_UNIFIED_H
#define CH552_USB_UNIFIED_H

#include <stdint.h>
#include "Layout.h"

#ifdef HOST_TEST
#define __xdata
extern uint8_t usb_uid[4];
extern uint8_t usb_product[66];
extern uint8_t usb_prod_mode;
extern uint8_t usb_wire[32];
extern uint8_t bios_df_buf[12];
#else
extern __xdata __at(XRAM_UID_ADDR)   uint8_t usb_uid[4];
extern __xdata __at(XRAM_PROD_ADDR)  uint8_t usb_product[66];
extern __xdata __at(XRAM_PMODE_ADDR) uint8_t usb_prod_mode;
extern __xdata __at(XRAM_WIRE_ADDR)  uint8_t usb_wire[32];
extern __xdata __at(XRAM_DFTMP_ADDR) uint8_t bios_df_buf[12];
extern uint16_t bios_crc16_acc;
#endif

void usb_init(void);
void usb_poll(void);
uint8_t usb_reset_seen(void);
uint8_t usb_vendor_receive_wire(void);
uint8_t usb_vendor_send_wire(void);
uint8_t usb_vendor_idle(void);
uint8_t usb_kbd_idle(void);
uint8_t usb_kbd_send_u16(uint16_t mod_usage);
uint8_t usb_kbd_leds(void);
uint8_t usb_kbd_has_led(void);

uint8_t bios_flash_prog(uint8_t enable);
uint8_t bios_code_write_raw(uint16_t addr, uint16_t val);
uint8_t bios_data_read(uint8_t pos);
uint8_t bios_data_write_u16(uint16_t pos_val);
uint8_t bios_cfg_write_stub(uint16_t addr);
uint8_t bios_df_select(uint8_t base);
uint8_t bios_df_commit_u16(uint16_t base_cur);
void bios_crc16_feed(uint8_t b);

#endif
