#ifndef CH552_LAYOUT_H
#define CH552_LAYOUT_H

/* Only fixed object ranges. The host cannot specify a Flash address. */
#define SYSTEM_BASE 0x1780u
#define TRAILER     0x2de0u
#define SETTINGS    0x2e00u
#define FACTORY_ISP 0x3800u
#define BODY_BYTES  (TRAILER - SYSTEM_BASE)
#define CONFIG_MAX  (FACTORY_ISP - SETTINGS - 16u)
#define NAME_MAX    64u
#define RECORD0     0x48u
#define RECORD1     0x64u
#define BOARD       0x52u
#define PROTOCOL    0x21u
#define WINDOW      800u    /* 10 ms ticks */
#define TRIAL_LIMIT 6000u
#define MARK        0xa55au
#define PENDING     1
#define TRIED       2
#define CONFIRMED   3
#define RECOVERY    0
#define TRIAL       1
#define NORMAL      2
#define SYSTEM      1
#define CONFIG      2
#define NAME        3
#define INFO        1
#define HOLD        2
#define ENTER       3
#define BEGIN       4
#define DATA        5
#define COMMIT      6
#define CONFIRM     7
#define READ        8
#define CANCEL      9
#define START       10
#define TRY_IMAGE   11
#define OK          0
#define FRAME       1
#define TARGET      2
#define ORDER       3
#define POWER       4
#define FAILURE     5
#define CONTENT     6
#define SAME        7
#define INVALID     8
#endif
