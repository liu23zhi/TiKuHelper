#ifndef TIKU_JSON_MIN_H
#define TIKU_JSON_MIN_H

#include <stddef.h>

/* Minimal strict JSON object field extractors (top-level keys of a JSON object). */
int tiku_json_get_string(const char *json, size_t len, const char *key, char *out, size_t out_cap);
int tiku_json_get_bool(const char *json, size_t len, const char *key, int *out);
int tiku_json_get_int(const char *json, size_t len, const char *key, long long *out);
int tiku_json_get_object(const char *json, size_t len, const char *key, const char **obj_start, size_t *obj_len);

/* Escape src as a JSON string body (without surrounding quotes). Returns 1 on success. */
int tiku_json_escape_string(const char *src, char *out, size_t out_cap);

#endif /* TIKU_JSON_MIN_H */
