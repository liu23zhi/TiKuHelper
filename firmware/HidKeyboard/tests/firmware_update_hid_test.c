#include <stdint.h>
#include <stdio.h>
#include <string.h>

#include "FirmwareGenerated.h"
#include "FirmwareConfig.h"
#include "FirmwareUpdateHid.h"

#define OP_INFO 1U
#define OP_BEGIN 2U
#define OP_DATA 3U
#define OP_COMMIT 4U
#define OP_CANCEL 5U

#define ST_OK 0U
#define ST_FRAME 1U
#define ST_BUSY 2U
#define ST_ORDER 3U
#define ST_CONTENT 4U
#define ST_FLASH 5U
#define ST_POWER 6U
#define ST_CHIP 7U

static uint8_t configMemory[FW_CONFIG_SLOT_SIZE];
static uint8_t hostChipId = 0x52U;
static uint8_t configIsValid = 1U;
static uint8_t failWrite = 0U;
static uint8_t corruptWrite = 0U;
static uint16_t hostNow = 1000U;

uint8_t firmwareUpdateHostChipId(void)
{
    return hostChipId;
}

uint8_t firmwareUpdateHostReadByte(uint16_t address)
{
    uint16_t offset;
    if (address < FW_CONFIG_ADDR || address >= (uint16_t)(FW_CONFIG_ADDR + FW_CONFIG_SLOT_SIZE)) {
        return 0xffU;
    }
    offset = (uint16_t)(address - FW_CONFIG_ADDR);
    return configMemory[offset];
}

uint8_t firmwareUpdateHostWriteWord(uint16_t address, uint16_t word)
{
    uint16_t offset;
    if (address < FW_CONFIG_ADDR || address >= (uint16_t)(FW_CONFIG_ADDR + FW_CONFIG_SLOT_SIZE) ||
        (address & 1U)) {
        return 0U;
    }
    if (failWrite) {
        return 0U;
    }
    offset = (uint16_t)(address - FW_CONFIG_ADDR);
    if (corruptWrite) {
        word ^= 0x0100U;
    }
    configMemory[offset] = (uint8_t)word;
    configMemory[offset + 1U] = (uint8_t)(word >> 8);
    return 1U;
}

uint8_t FirmwareConfig_ReadValid(FirmwareRequest *request)
{
    if (request) {
        request->action = FW_ACTION_URL;
        request->format = FW_FORMAT_URL;
        request->imeMode = FW_IME_MODE_DEFAULT;
        request->length = 0;
        request->data = 0;
    }
    return configIsValid;
}

typedef struct {
    uint8_t status;
    uint8_t seq;
    uint16_t token;
    uint16_t received;
    uint8_t op;
    uint8_t protocol;
} Reply;

static uint8_t failures;

static void check(int condition, const char *message)
{
    if (!condition) {
        fprintf(stderr, "FAIL: %s\n", message);
        failures++;
    }
}

static Reply exchange(uint8_t op, uint8_t seq, uint16_t token,
                      uint8_t p0, uint8_t p1, uint8_t p2, uint8_t p3)
{
    uint8_t frame[8];
    uint8_t reply[8];
    Reply result;
    frame[0] = op;
    frame[1] = seq;
    frame[2] = (uint8_t)token;
    frame[3] = (uint8_t)(token >> 8);
    frame[4] = p0;
    frame[5] = p1;
    frame[6] = p2;
    frame[7] = p3;
    FirmwareUpdateHid_SetReport(frame);
    FirmwareUpdateHid_Tick(hostNow);
    FirmwareUpdateHid_GetReport(reply);
    result.status = reply[0];
    result.seq = reply[1];
    result.token = (uint16_t)reply[2] | ((uint16_t)reply[3] << 8);
    result.received = (uint16_t)reply[4] | ((uint16_t)reply[5] << 8);
    result.op = reply[6];
    result.protocol = reply[7];
    return result;
}

static Reply begin(uint16_t length, uint16_t token, uint8_t flags)
{
    return exchange(OP_BEGIN, 2, token,
                    (uint8_t)length, (uint8_t)(length >> 8), flags, 0);
}

static Reply data(uint16_t token, uint8_t seq, uint8_t p0, uint8_t p1, uint8_t p2, uint8_t p3)
{
    return exchange(OP_DATA, seq, token, p0, p1, p2, p3);
}

static Reply commit(uint16_t token)
{
    return exchange(OP_COMMIT, 9, token, 0, 0, 0, 0);
}

static void resetHost(void)
{
    memset(configMemory, 0, sizeof(configMemory));
    hostChipId = 0x52U;
    configIsValid = 1U;
    failWrite = 0U;
    corruptWrite = 0U;
    hostNow = 1000U;
    FirmwareUpdateHid_Reset();
}

static void testInfoAndBegin(void)
{
    Reply reply;
    resetHost();
    reply = exchange(OP_INFO, 7, 0, 0, 0, 0, 0);
    check(reply.status == ST_OK && reply.seq == 7 && reply.op == OP_INFO, "INFO response");
    check(reply.protocol == FW_UPDATER_PROTOCOL_VERSION, "INFO protocol version");

    reply = begin(20U, 0x1234U, 0U);
    check(reply.status == ST_POWER, "BEGIN without write-enable flag");

    reply = begin(20U, 0x1234U, 1U);
    check(reply.status == ST_OK && reply.received == 0U, "BEGIN success");
    check(FirmwareUpdateHid_IsSessionActive() == 1U, "session active after BEGIN");
    reply = begin(20U, 0x5678U, 1U);
    check(reply.status == ST_BUSY, "second BEGIN while active");

    reply = data(0x1235U, 3, 1, 2, 3, 4);
    check(reply.status == ST_ORDER, "DATA with mismatched token");
    reply = data(0x1234U, 4, 1, 2, 3, 4);
    check(reply.status == ST_OK && reply.received == 4U, "first DATA frame");
    check(configMemory[0] == 1U && configMemory[1] == 2U &&
          configMemory[2] == 3U && configMemory[3] == 4U, "DATA writes four bytes");

    reply = exchange(OP_CANCEL, 5, 0x1234U, 0, 0, 0, 0);
    check(reply.status == ST_OK, "CANCEL active session");
    check(FirmwareUpdateHid_IsSessionActive() == 0U, "session inactive after CANCEL");
    reply = data(0x1234U, 6, 1, 2, 3, 4);
    check(reply.status == ST_ORDER, "DATA after CANCEL");
}

static void testCommitandContent(void)
{
    Reply reply;
    uint8_t i;
    resetHost();
    reply = begin(20U, 0x1111U, 1U);
    check(reply.status == ST_OK, "BEGIN for commit");
    for (i = 0; i < 5U; i++) {
        reply = data(0x1111U, (uint8_t)(10U + i), i, 0, 0, 0);
        check(reply.status == ST_OK, "DATA before commit");
    }
    reply = commit(0x1111U);
    check(reply.status == ST_OK, "COMMIT valid record");
    reply = data(0x1111U, 20, 0, 0, 0, 0);
    check(reply.status == ST_ORDER, "DATA after COMMIT");

    configIsValid = 0U;
    reply = begin(20U, 0x2222U, 1U);
    check(reply.status == ST_OK, "BEGIN for invalid record");
    for (i = 0; i < 5U; i++) {
        reply = data(0x2222U, (uint8_t)(30U + i), i, 0, 0, 0);
        check(reply.status == ST_OK, "DATA before invalid commit");
    }
    reply = commit(0x2222U);
    check(reply.status == ST_CONTENT, "COMMIT rejects invalid record");
}

static void testFlashingAndSession(void)
{
    Reply reply;
    uint8_t i;
    resetHost();
    (void)begin(20U, 0x3333U, 1U);
    failWrite = 1U;
    reply = data(0x3333U, 40, 1, 2, 3, 4);
    check(reply.status == ST_FLASH, "write failure reported");

    failWrite = 0U;
    resetHost();
    corruptWrite = 1U;
    (void)begin(20U, 0x4444U, 1U);
    reply = data(0x4444U, 41, 1, 2, 3, 4);
    check(reply.status == ST_FLASH, "readback mismatch reported");

    corruptWrite = 0U;
    resetHost();
    (void)begin(20U, 0x5555U, 1U);
    for (i = 0; i < 5U; i++) {
        reply = data(0x5555U, (uint8_t)(50U + i), i, 0, 0, 0);
        check(reply.status == ST_OK, "DATA before timeout");
    }
    hostNow += 30000U;
    FirmwareUpdateHid_Tick(hostNow);
    reply = data(0x5555U, 60, 0, 0, 0, 0);
    check(reply.status == ST_ORDER, "session timeout");
}

static void testChipAndFrame(void)
{
    Reply reply;
    resetHost();
    hostChipId = 0x54U;
    reply = exchange(OP_INFO, 1, 0, 0, 0, 0, 0);
    check(reply.status == ST_CHIP, "non-CH552 chip rejected");

    hostChipId = 0x52U;
    reply = exchange(0x7f, 1, 0, 0, 0, 0, 0);
    check(reply.status == ST_FRAME, "unknown operation rejected");
}

int main(void)
{
    testInfoAndBegin();
    testCommitandContent();
    testFlashingAndSession();
    testChipAndFrame();
    if (failures) {
        fprintf(stderr, "%u firmware updater host checks failed\n", failures);
        return 1;
    }
    printf("firmware updater host tests passed\n");
    return 0;
}
