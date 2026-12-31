/* SPDX-License-Identifier: MIT
 * HTTPS on the unit. From host/net/net.h of Slint Showcase (github.com/AYastrebov/sensus-slint, MIT, copyright 2026 AYastrebov); what the unit
 * wants was learnt there from aaayd's SPAppstore docs/network-requirements.md. Changed for SensusLLM: times, net_request, no position. */
#pragma once
#ifdef __cplusplus
extern "C" {
#endif
/* The GUI thread only. The unit opens its way out for one host at a time. */
int net_ask(const char *host);          /* 1 if the unit took the request */
void net_give_back(void);
/* Any thread, but one at a time: these share the socket library, the firewall rule and the answer. */
int net_answer(void);                   /* -1 none yet, 0 granted, else the unit's refusal */
int net_firewall(int all);              /* lets this program out, or all of them. 0, or an error; holds until net_firewall_end */
void net_firewall_end(void);
typedef struct { unsigned address; int found, tried; unsigned lookup_ms, connect_ms; } NetRoute;
int net_connect(const char *host, NetRoute *r);      /* a socket to port 443, or minus: the Winsock error, or NET_NO_... */
enum { NET_NO_SOCKETS = 1, NET_NO_NAMES };             /* no names: the lookup took more than ten seconds */
/* Sends the request, whole, over TLS 1.2 and closes the socket. The answer with its head goes to buf. BR_ERR_IO (31) with some bytes: the line
 * was closed without TLS's goodbye, so check that all is there. 0, or an error of BearSSL (bearssl_ssl.h, bearssl_x509.h), or NET_...
 * tls_ms: the handshake and the sending of the request. */
enum { NET_NO_RANDOM = 1001, NET_NO_CLOCK, NET_TIMEOUT, NET_NO_MEMORY };
int net_request(int socket, const char *host, const char *request, unsigned length, unsigned seconds, char *buf, unsigned n, unsigned *got, unsigned *tls_ms);
int net_clock(unsigned short *t);       /* the unit's UTC: year, month, weekday, day, hour, minute, second, ms */
#ifdef __cplusplus
}
#endif
