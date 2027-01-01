// Minimal CH552 register stand-ins. The host test supplies completed transactions.
static volatile uint8_t UEP0_CTRL, UEP0_T_LEN, UEP1_CTRL, UEP1_T_LEN, UEP2_CTRL, UEP2_T_LEN;
static volatile uint16_t UEP0_DMA, UEP1_DMA, UEP2_DMA;
static volatile uint8_t USB_INT_ST, USB_RX_LEN, USB_INT_FG, USB_INT_EN;
static volatile uint8_t USB_DEV_AD, USB_CTRL, UDEV_CTRL, UEP4_1_MOD, UEP2_3_MOD;
static volatile uint8_t EA, IE_USB, U_TOG_OK, UIF_TRANSFER, UIF_BUS_RST, UIF_SUSPEND;
enum {
    bUEP_R_TOG = 0x80, bUEP_T_TOG = 0x40,
    MASK_UEP_R_RES = 12, UEP_R_RES_ACK = 0, UEP_R_RES_NAK = 8, UEP_R_RES_STALL = 12,
    MASK_UEP_T_RES = 3, UEP_T_RES_ACK = 0, UEP_T_RES_NAK = 2, UEP_T_RES_STALL = 3,
    MASK_UIS_TOKEN = 0x30, MASK_UIS_ENDP = 15,
    UIS_TOKEN_OUT = 0, UIS_TOKEN_IN = 0x20, UIS_TOKEN_SETUP = 0x30,
    bUEP1_RX_EN = 0x80, bUEP1_TX_EN = 0x40,
    bUEP2_RX_EN = 0x08, bUEP2_TX_EN = 0x04,
    bUD_PD_DIS = 0x80, bUD_PORT_EN = 1,
    bUIE_BUS_RST = 1, bUIE_TRANSFER = 2, bUIE_SUSPEND = 4,
    bUC_DEV_PU_EN = 0x20, bUC_INT_BUSY = 8, bUC_DMA_EN = 1
};
