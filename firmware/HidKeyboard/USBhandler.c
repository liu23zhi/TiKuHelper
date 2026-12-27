#include "USBhandler.h"

#include "USBconstant.h"
#include "USBHIDKeyboard.h"
#include "FirmwareGenerated.h"
#include "FirmwareUpdateHid.h"

#ifndef HID_GET_IDLE
#define HID_GET_IDLE 0x02
#endif
#ifndef HID_GET_PROTOCOL
#define HID_GET_PROTOCOL 0x03
#endif
#ifndef HID_SET_IDLE
#define HID_SET_IDLE 0x0A
#endif
#ifndef HID_SET_PROTOCOL
#define HID_SET_PROTOCOL 0x0B
#endif

// Keyboard endpoint callbacks:
void USB_EP1_IN(void);
void USB_EP1_OUT(void);

__xdata __at (EP0_ADDR) uint8_t  Ep0Buffer[8];
__xdata __at (EP1_ADDR) uint8_t  Ep1Buffer[128];

#if (EP1_ADDR+128) > USER_USB_RAM
#error "This example needs more USB ram. Increase this setting in menu."
#endif

uint16_t SetupLen;
uint8_t SetupReq;
static uint8_t SetupValueH;
volatile uint8_t UsbConfig = 0;
static uint8_t HidIdleRate = 0;
static uint8_t HidProtocol = 1;

const __code uint8_t *pDescr;

volatile uint8_t usbMsgFlags = 0;

#if defined(__SDCC)
#pragma save
#pragma nooverlay
#endif

inline void NOP_Process(void) {}

void USB_EP0_SETUP(void)
{
    uint8_t len = USB_RX_LEN;
    if (len == (sizeof(USB_SETUP_REQ))) {
        SetupLen = ((uint16_t)UsbSetupBuf->wLengthH << 8) | (UsbSetupBuf->wLengthL);
        len = 0;
        SetupReq = UsbSetupBuf->bRequest;
        SetupValueH = UsbSetupBuf->wValueH;
        usbMsgFlags = 0;
        if ((UsbSetupBuf->bRequestType & USB_REQ_TYP_MASK) != USB_REQ_TYP_STANDARD) {
            switch ((UsbSetupBuf->bRequestType & USB_REQ_TYP_MASK)) {
                case USB_REQ_TYP_VENDOR:
                    len = 0xFF;
                    break;
                case USB_REQ_TYP_CLASS:
                    switch (SetupReq) {
                        case HID_GET_REPORT:
                            if (UsbSetupBuf->wValueH == 3 &&
                                UsbSetupBuf->wValueL == 0 &&
                                SetupLen == FW_UPDATER_FEATURE_SIZE) {
                                FirmwareUpdateHid_GetReport(Ep0Buffer);
                                len = FW_UPDATER_FEATURE_SIZE;
                            } else if (UsbSetupBuf->wValueH == 1 &&
                                       UsbSetupBuf->wValueL == 0 &&
                                       SetupLen >= 8) {
                                Keyboard_copyLastReport(Ep0Buffer);
                                len = 8;
                            } else {
                                len = 0xFF;
                            }
                            break;
                        case HID_SET_REPORT:
                            if ((UsbSetupBuf->wValueH == 3 &&
                                 UsbSetupBuf->wValueL == 0 &&
                                 SetupLen == FW_UPDATER_FEATURE_SIZE) ||
                                (UsbSetupBuf->wValueH == 2 && SetupLen <= 1)) {
                                break;
                            }
                            len = 0xFF;
                            break;
                        case HID_GET_IDLE:
                            Ep0Buffer[0] = HidIdleRate;
                            len = (SetupLen >= 1) ? 1 : 0;
                            break;
                        case HID_SET_IDLE:
                            HidIdleRate = UsbSetupBuf->wValueH;
                            len = 0;
                            break;
                        case HID_GET_PROTOCOL:
                            Ep0Buffer[0] = HidProtocol;
                            len = (SetupLen >= 1) ? 1 : 0;
                            break;
                        case HID_SET_PROTOCOL:
                            HidProtocol = UsbSetupBuf->wValueL;
                            len = 0;
                            break;
                        default:
                            len = 0xFF;
                            break;
                    }
                    break;
                default:
                    len = 0xFF;
                    break;
            }
        } else {
            switch (SetupReq) {
                case USB_GET_DESCRIPTOR:
                    switch (UsbSetupBuf->wValueH) {
                        case 1:
                            pDescr = DevDesc;
                            len = (uint8_t)DevDescLen;
                            break;
                        case 2:
                            pDescr = CfgDesc;
                            len = (uint8_t)CfgDescLen;
                            break;
                        case 3:
                            if (UsbSetupBuf->wValueL == 0) {
                                pDescr = LangDes;
                                len = (uint8_t)LangDesLen;
                            } else if (UsbSetupBuf->wValueL == 1) {
                                pDescr = Manuf_Des;
                                len = (uint8_t)Manuf_DesLen;
                            } else if (UsbSetupBuf->wValueL == 2) {
                                pDescr = Prod_Des;
                                len = (uint8_t)Prod_DesLen;
                            } else if (UsbSetupBuf->wValueL == 3) {
                                pDescr = SerDes;
                                len = (uint8_t)SerDesLen;
                            } else {
                                len = 0xFF;
                            }
                            break;
                        case 0x21:
                            if (UsbSetupBuf->wValueL == 0) {
                                pDescr = CfgDesc + 18;
                                len = 9;
                            } else {
                                len = 0xFF;
                            }
                            break;
                        case 0x22:
                            if (UsbSetupBuf->wValueL == 0) {
                                pDescr = ReportDesc;
                                len = (uint8_t)ReportDescLen;
                            } else {
                                len = 0xFF;
                            }
                            break;
                        default:
                            len = 0xFF;
                            break;
                    }
                    if (SetupReq == USB_GET_DESCRIPTOR && len != 0xFF) {
                        if (SetupLen > len) {
                            SetupLen = len;
                        }
                        len = SetupLen >= DEFAULT_ENDP0_SIZE ? DEFAULT_ENDP0_SIZE : (uint8_t)SetupLen;
                        for (uint8_t i = 0; i < len; i++) {
                            Ep0Buffer[i] = pDescr[i];
                        }
                        SetupLen -= len;
                        pDescr += len;
                    }
                    break;
                case USB_SET_ADDRESS:
                    SetupLen = UsbSetupBuf->wValueL;
                    break;
                case USB_GET_CONFIGURATION:
                    Ep0Buffer[0] = UsbConfig;
                    if (SetupLen >= 1) {
                        len = 1;
                    }
                    break;
                case USB_SET_CONFIGURATION:
                    UsbConfig = UsbSetupBuf->wValueL;
                    Keyboard_resetPipe();
                    break;
                case USB_GET_INTERFACE:
                    Ep0Buffer[0] = 0;
                    if (SetupLen >= 1) {
                        len = 1;
                    }
                    break;
                case USB_SET_INTERFACE:
                    break;
                case USB_CLEAR_FEATURE:
                    if ((UsbSetupBuf->bRequestType & 0x1F) == USB_REQ_RECIP_DEVICE) {
                        if ((((uint16_t)UsbSetupBuf->wValueH << 8) | UsbSetupBuf->wValueL) == 0x01) {
                            if (CfgDesc[7] & 0x20) {
                                // remote wake up
                            } else {
                                len = 0xFF;
                            }
                        } else {
                            len = 0xFF;
                        }
                    } else if ((UsbSetupBuf->bRequestType & USB_REQ_RECIP_MASK) == USB_REQ_RECIP_ENDP) {
                        if (UsbSetupBuf->wIndexL == 0x81) {
                            Keyboard_resetPipe();
                        } else if (UsbSetupBuf->wIndexL == 0x01) {
                            UEP1_CTRL = (UEP1_CTRL & ~(bUEP_R_TOG | MASK_UEP_R_RES)) | UEP_R_RES_ACK;
                        } else {
                            len = 0xFF;
                        }
                    } else {
                        len = 0xFF;
                    }
                    break;
                case USB_SET_FEATURE:
                    if ((UsbSetupBuf->bRequestType & 0x1F) == USB_REQ_RECIP_ENDP &&
                        UsbSetupBuf->wValueH == 0x00 &&
                        UsbSetupBuf->wValueL == 0x00 &&
                        UsbSetupBuf->wIndexH == 0x00) {
                        if (UsbSetupBuf->wIndexL == 0x81) {
                            UEP1_CTRL = (UEP1_CTRL & (~bUEP_T_TOG)) | UEP_T_RES_STALL;
                        } else if (UsbSetupBuf->wIndexL == 0x01) {
                            UEP1_CTRL = (UEP1_CTRL & (~bUEP_R_TOG)) | UEP_R_RES_STALL;
                        } else {
                            len = 0xFF;
                        }
                    } else {
                        len = 0xFF;
                    }
                    break;
                case USB_GET_STATUS:
                    Ep0Buffer[0] = 0x00;
                    Ep0Buffer[1] = 0x00;
                    if (SetupLen >= 2) {
                        len = 2;
                    } else {
                        len = (uint8_t)SetupLen;
                    }
                    break;
                default:
                    len = 0xFF;
                    break;
            }
        }
    } else {
        len = 0xFF;
    }
    if (len == 0xFF) {
        SetupReq = 0xFF;
        UEP0_CTRL = bUEP_R_TOG | bUEP_T_TOG | UEP_R_RES_STALL | UEP_T_RES_STALL;
    } else if (len <= DEFAULT_ENDP0_SIZE) {
        UEP0_T_LEN = len;
        UEP0_CTRL = bUEP_R_TOG | bUEP_T_TOG | UEP_R_RES_ACK | UEP_T_RES_ACK;
    } else {
        UEP0_T_LEN = 0;
        UEP0_CTRL = bUEP_R_TOG | bUEP_T_TOG | UEP_R_RES_ACK | UEP_T_RES_ACK;
    }
}

void USB_EP0_IN(void)
{
    switch (SetupReq) {
        case USB_GET_DESCRIPTOR: {
            uint8_t len = SetupLen >= DEFAULT_ENDP0_SIZE ? DEFAULT_ENDP0_SIZE : (uint8_t)SetupLen;
            for (uint8_t i = 0; i < len; i++) {
                Ep0Buffer[i] = pDescr[i];
            }
            SetupLen -= len;
            pDescr += len;
            UEP0_T_LEN = len;
            UEP0_CTRL ^= bUEP_T_TOG;
            break;
        }
        case USB_SET_ADDRESS:
            USB_DEV_AD = (USB_DEV_AD & bUDA_GP_BIT) | (uint8_t)SetupLen;
            UEP0_CTRL = UEP_R_RES_ACK | UEP_T_RES_NAK;
            break;
        default:
            UEP0_T_LEN = 0;
            UEP0_CTRL = UEP_R_RES_ACK | UEP_T_RES_NAK;
            break;
    }
}

void USB_EP0_OUT(void)
{
    if (SetupReq == HID_SET_REPORT &&
        SetupValueH == 3 &&
        USB_RX_LEN == FW_UPDATER_FEATURE_SIZE &&
        U_TOG_OK) {
        FirmwareUpdateHid_SetReport(Ep0Buffer);
    } else if (SetupReq == HID_SET_REPORT &&
               SetupValueH == 2 &&
               USB_RX_LEN == 1 &&
               U_TOG_OK) {
        Keyboard_setLEDStatus(Ep0Buffer[0]);
    }
    UEP0_T_LEN = 0;
    UEP0_CTRL ^= bUEP_R_TOG;
}

void USBInterrupt(void)
{
    if (UIF_TRANSFER) {
        uint8_t callIndex = USB_INT_ST & MASK_UIS_ENDP;
        switch (USB_INT_ST & MASK_UIS_TOKEN) {
            case UIS_TOKEN_OUT:
                switch (callIndex) {
                    case 0: EP0_OUT_Callback(); break;
                    case 1: EP1_OUT_Callback(); break;
                    case 2: EP2_OUT_Callback(); break;
                    case 3: EP3_OUT_Callback(); break;
                    case 4: EP4_OUT_Callback(); break;
                    default: break;
                }
                break;
            case UIS_TOKEN_SOF:
                switch (callIndex) {
                    case 0: EP0_SOF_Callback(); break;
                    case 1: EP1_SOF_Callback(); break;
                    case 2: EP2_SOF_Callback(); break;
                    case 3: EP3_SOF_Callback(); break;
                    case 4: EP4_SOF_Callback(); break;
                    default: break;
                }
                break;
            case UIS_TOKEN_IN:
                switch (callIndex) {
                    case 0: EP0_IN_Callback(); break;
                    case 1: EP1_IN_Callback(); break;
                    case 2: EP2_IN_Callback(); break;
                    case 3: EP3_IN_Callback(); break;
                    case 4: EP4_IN_Callback(); break;
                    default: break;
                }
                break;
            case UIS_TOKEN_SETUP:
                switch (callIndex) {
                    case 0: EP0_SETUP_Callback(); break;
                    case 1: EP1_SETUP_Callback(); break;
                    case 2: EP2_SETUP_Callback(); break;
                    case 3: EP3_SETUP_Callback(); break;
                    case 4: EP4_SETUP_Callback(); break;
                    default: break;
                }
                break;
        }
        UIF_TRANSFER = 0;
    }

    if (UIF_BUS_RST) {
        UEP0_CTRL = UEP_R_RES_ACK | UEP_T_RES_NAK;
        USB_DEV_AD = 0x00;
        UsbConfig = 0;
        HidIdleRate = 0;
        HidProtocol = 1;
        Keyboard_resetState();
        FirmwareUpdateHid_Reset();
        UIF_SUSPEND = 0;
        UIF_TRANSFER = 0;
        UIF_BUS_RST = 0;
    }

    if (UIF_SUSPEND) {
        UIF_SUSPEND = 0;
        if (!(USB_MIS_ST & bUMS_SUSPEND)) {
            USB_INT_FG = 0xFF;
        }
    }
}

#if defined(__SDCC)
#pragma restore
#endif

void USBDeviceCfg(void)
{
    USB_CTRL = 0x00;
    USB_CTRL &= ~bUC_HOST_MODE;
    USB_CTRL |= bUC_DEV_PU_EN | bUC_INT_BUSY | bUC_DMA_EN;
    USB_DEV_AD = 0x00;
    USB_CTRL &= ~bUC_LOW_SPEED;
    UDEV_CTRL &= ~bUD_LOW_SPEED;
    UDEV_CTRL = bUD_PD_DIS;
    UDEV_CTRL |= bUD_PORT_EN;
}

void USBDeviceIntCfg(void)
{
    USB_INT_EN |= bUIE_SUSPEND;
    USB_INT_EN |= bUIE_TRANSFER;
    USB_INT_EN |= bUIE_BUS_RST;
    USB_INT_FG |= 0x1F;
    IE_USB = 1;
    EA = 1;
}

void USBDeviceEndPointCfg(void)
{
    UEP1_DMA = (uint16_t)Ep1Buffer;
    UEP1_CTRL = bUEP_AUTO_TOG | UEP_T_RES_NAK | UEP_R_RES_ACK;
    UEP0_DMA = (uint16_t)Ep0Buffer;
    UEP4_1_MOD = 0xC0;
    UEP0_CTRL = UEP_R_RES_ACK | UEP_T_RES_NAK;
}
