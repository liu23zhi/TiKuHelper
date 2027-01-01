cmake_minimum_required(VERSION 3.20)
project(TikuBootstrap C)

set(CMAKE_C_STANDARD 99)
set(CMAKE_C_STANDARD_REQUIRED ON)

option(TIKU_USE_MBEDTLS "Link statically against mbed TLS 3.6 LTS for independent Win7-Win11 TLS 1.2/1.3" ON)
set(TIKU_MBEDTLS_DIR "" CACHE PATH "Path to extracted mbedtls-3.6.x source tree")
set(TIKU_SPKI_PIN_PRIMARY "" CACHE STRING "Optional primary SPKI SHA-256 hex pin")
set(TIKU_SPKI_PIN_BACKUP "" CACHE STRING "Optional backup SPKI SHA-256 hex pin")
set(TIKU_MANIFEST_ED25519_PUBKEY_HEX "" CACHE STRING "Optional Ed25519 manifest signing public key (64 hex)")

# Force static MSVC CRT (/MT) so Windows 7 RTM runs with zero external VC++ redistributable DLLs.
if(MSVC)
    set(CMAKE_MSVC_RUNTIME_LIBRARY "MultiThreaded$<$<CONFIG:Debug>:Debug>")
    add_compile_options(/W4 /utf-8 /D_CRT_SECURE_NO_WARNINGS /D_WIN32_WINNT=0x0601 /DWINVER=0x0601)
endif()

if(TIKU_USE_MBEDTLS)
    if(NOT TIKU_MBEDTLS_DIR OR NOT EXISTS "${TIKU_MBEDTLS_DIR}/CMakeLists.txt")
        message(FATAL_ERROR "TIKU_MBEDTLS_DIR must point to extracted mbedtls-3.6.x source directory")
    endif()
    set(ENABLE_TESTING OFF CACHE BOOL "" FORCE)
    set(ENABLE_PROGRAMS OFF CACHE BOOL "" FORCE)
    set(USE_SHARED_MBEDTLS_LIBRARY OFF CACHE BOOL "" FORCE)
    set(USE_STATIC_MBEDTLS_LIBRARY ON CACHE BOOL "" FORCE)
    set(MBEDTLS_FATAL_WARNINGS OFF CACHE BOOL "" FORCE)
    add_subdirectory("${TIKU_MBEDTLS_DIR}" "${CMAKE_BINARY_DIR}/mbedtls" EXCLUDE_FROM_ALL)
endif()

set(TIKU_SOURCES
    src/main.c
    src/aux_hid_detect.c
    src/window_policy.c
    src/json_min.c
    src/ed25519_verify.c
    src/tls_http.c
    src/protocol_v2.c
    src/self_update.c
)

if(WIN32)
    list(APPEND TIKU_SOURCES TikuBootstrap.manifest)
endif()

add_executable(TikuBootstrap ${TIKU_SOURCES})

if(TIKU_USE_MBEDTLS)
    target_compile_definitions(TikuBootstrap PRIVATE TIKU_USE_MBEDTLS=1)
    target_link_libraries(TikuBootstrap PRIVATE mbedtls mbedx509 mbedcrypto)
endif()

if(NOT "${TIKU_SPKI_PIN_PRIMARY}" STREQUAL "")
    target_compile_definitions(TikuBootstrap PRIVATE "TIKU_SPKI_PIN_PRIMARY=\"${TIKU_SPKI_PIN_PRIMARY}\"")
endif()
if(NOT "${TIKU_SPKI_PIN_BACKUP}" STREQUAL "")
    target_compile_definitions(TikuBootstrap PRIVATE "TIKU_SPKI_PIN_BACKUP=\"${TIKU_SPKI_PIN_BACKUP}\"")
endif()
if(NOT "${TIKU_MANIFEST_ED25519_PUBKEY_HEX}" STREQUAL "")
    target_compile_definitions(TikuBootstrap PRIVATE "TIKU_MANIFEST_ED25519_PUBKEY_HEX=\"${TIKU_MANIFEST_ED25519_PUBKEY_HEX}\"")
endif()

if(WIN32)
    target_link_libraries(TikuBootstrap PRIVATE ws2_32 setupapi hid user32 advapi32 crypt32 bcrypt)
    if(MSVC)
        # Ensure Windows 7 (6.01) subsystem compatibility for both x86 and x64
        target_link_options(TikuBootstrap PRIVATE /SUBSYSTEM:CONSOLE,6.01)
    endif()
endif()
