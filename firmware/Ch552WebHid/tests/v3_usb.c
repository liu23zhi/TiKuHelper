/* Host-only tests for v2/UsbUnified.c: 2-interface Composite USB HID
 * (Interface 0 Boot Keyboard EP1 IN 8B + Interface 1 Vendor WebHID 0xFF52:2 EP2 IN/OUT 32B),
 * ChipSN serial descriptor, Boot0 vs OnlyA dynamic UTF-16LE product name, LED SET_REPORT, and stalls. */
#include <assert.h>
#include <stdio.h>
#include <string.h>

#define __xdata
#define __code
#define __at(x)
#include "v2/UsbUnified.c"

#define EP0_RX (UEP0_CTRL & MASK_UEP_R_RES)
#define EP0_TX (UEP0_CTRL & MASK_UEP_T_RES)
#define EP1_TX (UEP1_CTRL & MASK_UEP_T_RES)
#define EP2_RX (UEP2_CTRL & MASK_UEP_R_RES)
#define EP2_TX (UEP2_CTRL & MASK_UEP_T_RES)

static void transfer(uint8_t token, uint8_t len, uint8_t tog_ok) {
    USB_INT_ST = token;
    USB_RX_LEN = len;
    U_TOG_OK = tog_ok;
    UIF_TRANSFER = 1;
    usb_poll();
    assert(!UIF_TRANSFER);
}

static void setup(uint8_t type, uint8_t req, uint16_t val, uint16_t idx, uint16_t len) {
    uint8_t b[8] = {
        type, req, (uint8_t)val, (uint8_t)(val >> 8),
        (uint8_t)idx, (uint8_t)(idx >> 8), (uint8_t)len, (uint8_t)(len >> 8)
    };
    for (unsigned i = 0; i < 8; i++) ep0[i] = b[i];
    transfer(UIS_TOKEN_SETUP, 8, 1);
}

static void status_in(void) {
    assert(EP0_TX == UEP_T_RES_ACK && !UEP0_T_LEN && (UEP0_CTRL & bUEP_T_TOG));
    transfer(UIS_TOKEN_IN, 0, 1);
    assert(EP0_TX == UEP_T_RES_NAK);
}

static void check_read(const uint8_t *expected, unsigned size, unsigned requested) {
    unsigned got = 0, pkts = 0;
    while (EP0_TX == UEP_T_RES_ACK) {
        assert(UEP0_T_LEN <= 8 && pkts < 64);
        assert(!!(UEP0_CTRL & bUEP_T_TOG) == !(pkts % 2));
        assert(got + UEP0_T_LEN <= size && got + UEP0_T_LEN <= requested);
        for (unsigned i = 0; i < UEP0_T_LEN; i++) assert(ep0[i] == expected[got++]);
        pkts++;
        transfer(UIS_TOKEN_IN, 0, 1);
    }
    assert(got == (size < requested ? size : requested));
    assert(pkts == (got + 7) / 8 + (got < requested && got % 8 == 0));
    assert(EP0_TX == UEP_T_RES_NAK && EP0_RX == UEP_R_RES_ACK && (UEP0_CTRL & bUEP_R_TOG));
    transfer(UIS_TOKEN_OUT, 0, 1);
}

static void reset_bus(void) {
    UIF_BUS_RST = UIF_TRANSFER = 1;
    usb_poll();
    assert(!USB_DEV_AD && !UIF_TRANSFER && !UIF_BUS_RST && !configured);
    assert(EP1_TX == UEP_T_RES_NAK && EP2_RX == UEP_R_RES_NAK && EP2_TX == UEP_T_RES_NAK);
}

int main(void) {
    uint8_t msg[32];
    for (unsigned i = 0; i < 32; i++) msg[i] = (uint8_t)(i + 1u);

    usb_uid[0] = 0xDE; usb_uid[1] = 0xAD; usb_uid[2] = 0xBE; usb_uid[3] = 0xEF;
    usb_prod_mode = 0;

    IE_USB = 1;
    usb_init();
    assert(!IE_USB && UEP0_DMA == XRAM_EP0_ADDR && UEP1_DMA == XRAM_EP1_ADDR && UEP2_DMA == XRAM_EP2_ADDR);
    assert(!usb_vendor_idle() && !usb_kbd_idle());
    reset_bus();

    /* Device descriptor: VID=0x1209, PID=0xC55D, bcdDevice=0x0300, iProduct=1, iSerial=2 */
    assert(sizeof(device_desc) == 18 && device_desc[7] == 8);
    assert(!memcmp(device_desc + 8, (uint8_t[]){0x09, 0x12, 0x5D, 0xC5, 0x00, 0x03}, 6));
    assert(device_desc[15] == 1 && device_desc[16] == 2);

    /* Composite 2-interface Configuration descriptor (66 bytes) */
    assert(sizeof(config_desc) == 66 && config_desc[2] == 66 && config_desc[4] == 2);
    /* Interface 0: Boot Keyboard EP1 IN 8B */
    assert(config_desc[14] == 3 && config_desc[15] == 1 && config_desc[16] == 1);
    assert(config_desc[25] == sizeof(kbd_report_desc));
    assert(config_desc[29] == 0x81 && config_desc[31] == 8);
    /* Interface 1: Vendor WebHID 0xFF52:2 EP2 IN/OUT 32B */
    assert(config_desc[39] == 3 && config_desc[40] == 0 && config_desc[41] == 0);
    assert(config_desc[50] == sizeof(vendor_report_desc));
    assert(config_desc[54] == 0x82 && config_desc[56] == 32);
    assert(config_desc[61] == 0x02 && config_desc[63] == 32);
    assert(!memchr(kbd_report_desc, 0x85, sizeof(kbd_report_desc)));
    assert(!memchr(vendor_report_desc, 0x85, sizeof(vendor_report_desc)));

    setup(0x80, USB_GET_DESCRIPTOR, 0x0100, 0, 18);
    check_read(device_desc, 18, 18);
    setup(0x00, USB_SET_ADDRESS, 42, 0, 0);
    status_in();
    assert(USB_DEV_AD == 42);
    setup(0x80, USB_GET_DESCRIPTOR, 0x0200, 0, 255);
    check_read(config_desc, sizeof(config_desc), 255);
    setup(0x80, USB_GET_DESCRIPTOR, 0x0300, 0, 255);
    check_read(lang_desc, sizeof(lang_desc), 255);

    /* Serial string = uppercase hex of usb_uid (DEADBEEF) */
    setup(0x80, USB_GET_DESCRIPTOR, 0x0302, 0x0409, 255);
    check_read((uint8_t[]){18, 3, 'D',0,'E',0,'A',0,'D',0,'B',0,'E',0,'E',0,'F',0}, 18, 255);

    /* Boot0 product name */
    setup(0x80, USB_GET_DESCRIPTOR, 0x0301, 0x0409, 255);
    check_read(boot0_product_desc, sizeof(boot0_product_desc), 255);

    /* OnlyA dynamic UTF-16LE product name including CJK + surrogate pair */
    usb_prod_mode = 1;
    usb_product[0] = 66;
    usb_product[1] = 3;
    for (unsigned i = 2; i < 62; i += 2) { usb_product[i] = 0x2D; usb_product[i + 1] = 0x4E; }
    memcpy(usb_product + 62, (uint8_t[]){0x3D, 0xD8, 0x00, 0xDE}, 4);
    setup(0x80, USB_GET_DESCRIPTOR, 0x0301, 0x0409, 255);
    check_read(usb_product, 66, 255);
    usb_product[0] = 3; /* odd/invalid */
    setup(0x80, USB_GET_DESCRIPTOR, 0x0301, 0x0409, 255);
    assert(EP0_TX == UEP_T_RES_STALL);

    /* Configure device */
    setup(0x00, USB_SET_CONFIGURATION, 1, 0, 0);
    status_in();
    assert(configured == 1 && usb_reset_seen() && !usb_reset_seen());
    assert(usb_vendor_idle() && usb_kbd_idle());

    /* Interface 0 & Interface 1 report descriptors */
    setup(0x81, USB_GET_DESCRIPTOR, 0x2200, 0, 255);
    check_read(kbd_report_desc, sizeof(kbd_report_desc), 255);
    setup(0x81, USB_GET_DESCRIPTOR, 0x2200, 1, 255);
    check_read(vendor_report_desc, sizeof(vendor_report_desc), 255);

    /* Keyboard LED SET_REPORT on Interface 0 */
    assert(!usb_kbd_has_led() && usb_kbd_leds() == 0);
    setup(0x21, HID_SET_REPORT, 0x0200, 0, 1);
    ep0[0] = 0x02; /* CapsLock ON */
    transfer(UIS_TOKEN_OUT, 1, 1);
    status_in();
    assert(usb_kbd_has_led() && usb_kbd_leds() == 0x02);

    /* Keyboard IN report on EP1 */
    assert(usb_kbd_send_u16(0x02 | (0x04u << 8)));
    assert(!usb_kbd_idle() && ep1[0] == 0x02 && ep1[2] == 0x04 && UEP1_T_LEN == 8);
    transfer(UIS_TOKEN_IN | 1, 0, 1);
    assert(usb_kbd_idle() && EP1_TX == UEP_T_RES_NAK);

    /* Vendor EP2 OUT -> usb_vendor_receive_wire -> usb_vendor_send_wire -> EP2 IN */
    for (unsigned i = 0; i < 32; i++) ep2[i] = msg[i];
    transfer(UIS_TOKEN_OUT | 2, 32, 1);
    assert(EP2_RX == UEP_R_RES_NAK);
    assert(usb_vendor_receive_wire() && !memcmp(usb_wire, msg, 32) && EP2_RX == UEP_R_RES_ACK);

    /* Reject bad toggle and wrong length */
    transfer(UIS_TOKEN_OUT | 2, 32, 0);
    assert(!usb_vendor_receive_wire());
    transfer(UIS_TOKEN_OUT | 2, 31, 1);
    assert(!usb_vendor_receive_wire());

    assert(usb_vendor_send_wire() && !usb_vendor_idle() && EP2_TX == UEP_T_RES_ACK && UEP2_T_LEN == 32);
    for (unsigned i = 0; i < 32; i++) assert(ep2[64 + i] == msg[i]);
    transfer(UIS_TOKEN_IN | 2, 0, 1);
    assert(usb_vendor_idle() && EP2_TX == UEP_T_RES_NAK);

    /* Control fallback SET_REPORT on Interface 1 (4 x 8B packets) */
    setup(0x21, HID_SET_REPORT, 0x0200, 1, 32);
    for (unsigned j = 0; j < 4; j++) {
        for (unsigned i = 0; i < 8; i++) ep0[i] = (uint8_t)(0xA0u + j * 8 + i);
        transfer(UIS_TOKEN_OUT, 8, 1);
    }
    status_in();
    assert(usb_vendor_receive_wire() && usb_wire[0] == 0xA0 && usb_wire[31] == 0xBF);

    /* Endpoint HALT/CLEAR on EP2 IN & OUT */
    for (unsigned dir = 0; dir < 2; dir++) {
        uint8_t ep = dir ? 0x82 : 0x02;
        setup(2, USB_SET_FEATURE, 0, ep, 0);
        status_in();
        assert(dir ? EP2_TX == UEP_T_RES_STALL : EP2_RX == UEP_R_RES_STALL);
        setup(0x82, USB_GET_STATUS, 0, ep, 2);
        check_read((uint8_t[]){1, 0}, 2, 2);
        setup(2, USB_CLEAR_FEATURE, 0, ep, 0);
        status_in();
        assert(dir ? EP2_TX == UEP_T_RES_NAK : EP2_RX == UEP_R_RES_ACK);
    }

    puts("CH552 v3 unified 2-interface Composite USB HID tests passed");
    return 0;
}
