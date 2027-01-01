#include "json_min.h"

#include <ctype.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

static void skip_ws(const char *s, size_t len, size_t *pos) {
    while (*pos < len && (s[*pos] == ' ' || s[*pos] == '\t' || s[*pos] == '\r' || s[*pos] == '\n')) {
        (*pos)++;
    }
}

static int hex_val(char c) {
    if (c >= '0' && c <= '9') return c - '0';
    if (c >= 'a' && c <= 'f') return c - 'a' + 10;
    if (c >= 'A' && c <= 'F') return c - 'A' + 10;
    return -1;
}

static int parse_json_string(const char *s, size_t len, size_t *pos, char *out, size_t out_cap) {
    size_t w = 0;
    if (*pos >= len || s[*pos] != '"') {
        return 0;
    }
    (*pos)++;
    while (*pos < len) {
        char c = s[(*pos)++];
        if (c == '"') {
            if (out && out_cap > 0) {
                out[w] = '\0';
            }
            return 1;
        }
        if ((unsigned char)c < 0x20) {
            return 0;
        }
        if (c == '\\') {
            if (*pos >= len) return 0;
            char e = s[(*pos)++];
            char decoded = 0;
            switch (e) {
                case '"':  decoded = '"'; break;
                case '\\': decoded = '\\'; break;
                case '/':  decoded = '/'; break;
                case 'b':  decoded = '\b'; break;
                case 'f':  decoded = '\f'; break;
                case 'n':  decoded = '\n'; break;
                case 'r':  decoded = '\r'; break;
                case 't':  decoded = '\t'; break;
                case 'u': {
                    int h0, h1, h2, h3;
                    unsigned int cp;
                    if (*pos + 4 > len) return 0;
                    h0 = hex_val(s[*pos]);
                    h1 = hex_val(s[*pos + 1]);
                    h2 = hex_val(s[*pos + 2]);
                    h3 = hex_val(s[*pos + 3]);
                    if (h0 < 0 || h1 < 0 || h2 < 0 || h3 < 0) return 0;
                    *pos += 4;
                    cp = (unsigned int)((h0 << 12) | (h1 << 8) | (h2 << 4) | h3);
                    if (cp < 0x80) {
                        if (out) {
                            if (w + 1 >= out_cap) return 0;
                            out[w++] = (char)cp;
                        }
                    } else if (cp < 0x800) {
                        if (out) {
                            if (w + 2 >= out_cap) return 0;
                            out[w++] = (char)(0xC0 | (cp >> 6));
                            out[w++] = (char)(0x80 | (cp & 0x3F));
                        }
                    } else {
                        if (out) {
                            if (w + 3 >= out_cap) return 0;
                            out[w++] = (char)(0xE0 | (cp >> 12));
                            out[w++] = (char)(0x80 | ((cp >> 6) & 0x3F));
                            out[w++] = (char)(0x80 | (cp & 0x3F));
                        }
                    }
                    continue;
                }
                default:
                    return 0;
            }
            if (out) {
                if (w + 1 >= out_cap) return 0;
                out[w++] = decoded;
            }
        } else {
            if (out) {
                if (w + 1 >= out_cap) return 0;
                out[w++] = c;
            }
        }
    }
    return 0;
}

static int skip_json_value(const char *s, size_t len, size_t *pos, int depth) {
    if (depth > 32) return 0;
    skip_ws(s, len, pos);
    if (*pos >= len) return 0;
    char c = s[*pos];
    if (c == '"') {
        return parse_json_string(s, len, pos, NULL, 0);
    }
    if (c == '{' || c == '[') {
        char close = (c == '{') ? '}' : ']';
        (*pos)++;
        skip_ws(s, len, pos);
        if (*pos < len && s[*pos] == close) {
            (*pos)++;
            return 1;
        }
        for (;;) {
            if (c == '{') {
                if (!parse_json_string(s, len, pos, NULL, 0)) return 0;
                skip_ws(s, len, pos);
                if (*pos >= len || s[*pos] != ':') return 0;
                (*pos)++;
            }
            if (!skip_json_value(s, len, pos, depth + 1)) return 0;
            skip_ws(s, len, pos);
            if (*pos >= len) return 0;
            if (s[*pos] == close) {
                (*pos)++;
                return 1;
            }
            if (s[*pos] != ',') return 0;
            (*pos)++;
            skip_ws(s, len, pos);
        }
    }
    if (c == 't' && *pos + 4 <= len && memcmp(s + *pos, "true", 4) == 0) {
        *pos += 4;
        return 1;
    }
    if (c == 'f' && *pos + 5 <= len && memcmp(s + *pos, "false", 5) == 0) {
        *pos += 5;
        return 1;
    }
    if (c == 'n' && *pos + 4 <= len && memcmp(s + *pos, "null", 4) == 0) {
        *pos += 4;
        return 1;
    }
    if (c == '-' || (c >= '0' && c <= '9')) {
        size_t start = *pos;
        if (s[*pos] == '-') (*pos)++;
        if (*pos >= len || !isdigit((unsigned char)s[*pos])) return 0;
        while (*pos < len && isdigit((unsigned char)s[*pos])) (*pos)++;
        if (*pos < len && s[*pos] == '.') {
            (*pos)++;
            if (*pos >= len || !isdigit((unsigned char)s[*pos])) return 0;
            while (*pos < len && isdigit((unsigned char)s[*pos])) (*pos)++;
        }
        if (*pos < len && (s[*pos] == 'e' || s[*pos] == 'E')) {
            (*pos)++;
            if (*pos < len && (s[*pos] == '+' || s[*pos] == '-')) (*pos)++;
            if (*pos >= len || !isdigit((unsigned char)s[*pos])) return 0;
            while (*pos < len && isdigit((unsigned char)s[*pos])) (*pos)++;
        }
        return *pos > start;
    }
    return 0;
}

static int find_key_value(const char *json, size_t len, const char *key, size_t *val_start, size_t *val_end) {
    size_t pos = 0;
    char kbuf[128];

    if (!json || !key) return 0;
    skip_ws(json, len, &pos);
    if (pos >= len || json[pos] != '{') return 0;
    pos++;
    skip_ws(json, len, &pos);
    if (pos < len && json[pos] == '}') return 0;

    for (;;) {
        size_t vs, ve;
        skip_ws(json, len, &pos);
        if (!parse_json_string(json, len, &pos, kbuf, sizeof(kbuf))) return 0;
        skip_ws(json, len, &pos);
        if (pos >= len || json[pos] != ':') return 0;
        pos++;
        skip_ws(json, len, &pos);
        vs = pos;
        if (!skip_json_value(json, len, &pos, 0)) return 0;
        ve = pos;
        if (strcmp(kbuf, key) == 0) {
            *val_start = vs;
            *val_end = ve;
            return 1;
        }
        skip_ws(json, len, &pos);
        if (pos >= len) return 0;
        if (json[pos] == '}') return 0;
        if (json[pos] != ',') return 0;
        pos++;
    }
}

int tiku_json_get_string(const char *json, size_t len, const char *key, char *out, size_t out_cap) {
    size_t vs = 0, ve = 0, p;
    if (!out || out_cap == 0) return 0;
    out[0] = '\0';
    if (!find_key_value(json, len, key, &vs, &ve)) return 0;
    p = vs;
    return parse_json_string(json, ve, &p, out, out_cap) && p == ve;
}

int tiku_json_get_bool(const char *json, size_t len, const char *key, int *out) {
    size_t vs = 0, ve = 0;
    if (!out) return 0;
    if (!find_key_value(json, len, key, &vs, &ve)) return 0;
    if (ve - vs == 4 && memcmp(json + vs, "true", 4) == 0) {
        *out = 1;
        return 1;
    }
    if (ve - vs == 5 && memcmp(json + vs, "false", 5) == 0) {
        *out = 0;
        return 1;
    }
    return 0;
}

int tiku_json_get_int(const char *json, size_t len, const char *key, long long *out) {
    size_t vs = 0, ve = 0;
    char tmp[64];
    char *endp = NULL;
    long long v;
    if (!out) return 0;
    if (!find_key_value(json, len, key, &vs, &ve)) return 0;
    if (ve <= vs || ve - vs >= sizeof(tmp)) return 0;
    memcpy(tmp, json + vs, ve - vs);
    tmp[ve - vs] = '\0';
    v = strtoll(tmp, &endp, 10);
    if (!endp || *endp != '\0') return 0;
    *out = v;
    return 1;
}

int tiku_json_get_object(const char *json, size_t len, const char *key, const char **obj_start, size_t *obj_len) {
    size_t vs = 0, ve = 0;
    if (!obj_start || !obj_len) return 0;
    if (!find_key_value(json, len, key, &vs, &ve)) return 0;
    if (ve <= vs || json[vs] != '{') return 0;
    *obj_start = json + vs;
    *obj_len = ve - vs;
    return 1;
}

int tiku_json_escape_string(const char *src, char *out, size_t out_cap) {
    size_t w = 0;
    if (!src || !out || out_cap == 0) return 0;
    while (*src) {
        unsigned char c = (unsigned char)*src++;
        if (c == '"' || c == '\\') {
            if (w + 2 >= out_cap) return 0;
            out[w++] = '\\';
            out[w++] = (char)c;
        } else if (c == '\n') {
            if (w + 2 >= out_cap) return 0;
            out[w++] = '\\';
            out[w++] = 'n';
        } else if (c == '\r') {
            if (w + 2 >= out_cap) return 0;
            out[w++] = '\\';
            out[w++] = 'r';
        } else if (c == '\t') {
            if (w + 2 >= out_cap) return 0;
            out[w++] = '\\';
            out[w++] = 't';
        } else if (c < 0x20) {
            if (w + 6 >= out_cap) return 0;
            snprintf(out + w, out_cap - w, "\\u%04x", c);
            w += 6;
        } else {
            if (w + 1 >= out_cap) return 0;
            out[w++] = (char)c;
        }
    }
    out[w] = '\0';
    return 1;
}
