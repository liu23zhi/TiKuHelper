/* Generated from web/src/utils/hidFirmwareImage.mjs by tools/generate-firmware-header.mjs. */
#ifndef FIRMWARE_GENERATED_H
#define FIRMWARE_GENERATED_H

#define FW_IMAGE_SIZE 0x3800U
#define FW_CODE_LIMIT 0x2400U
#define FW_RUN_COMMAND_LIMIT 255U
#define FW_CONFIG_ADDR 0x2400U
#define FW_CONFIG_SLOT_SIZE 0x1400U
#define FW_RECORD_HEADER_SIZE 16U
#define FW_RECORD_VERSION 1U
#define FW_MAX_COMMAND_BYTES 0x13F0U

#define FW_RECORD_MAGIC_0 0x54U
#define FW_RECORD_MAGIC_1 0x4BU
#define FW_RECORD_MAGIC_2 0x48U
#define FW_RECORD_MAGIC_3 0x57U

#define FW_ACTION_URL 0U
#define FW_ACTION_SCRIPT 1U

#define FW_FORMAT_URL 0U
#define FW_FORMAT_PS1 1U
#define FW_FORMAT_HTA 2U

#define FW_IME_MODE_ALT_CODE 0U
#define FW_IME_MODE_CAPS_LOCK 1U
#define FW_IME_MODE_DEFAULT FW_IME_MODE_ALT_CODE

#define FW_DEFAULT_URL "https://tiku.zelly.cn"

#endif
