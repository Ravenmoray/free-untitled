# Untitled: doas, the administrator's tool for running commands as root,
# from contrib/doas, and a sudo command that hands sudo's common uses to
# it.  See contrib/doas/UNTITLED.md.

DOASDIR=	${SRCTOP}/contrib/doas
.PATH:	${DOASDIR}

PROG=	doas
SRCS=	doas.c env.c parse.y
MAN=	doas.1 doas.conf.5 sudo.8

CFLAGS+=	-I${DOASDIR} -I. -DUSE_PAM -DHAVE_LOGIN_CAP_H \
		-DDOAS_CONF=\"/etc/doas.conf\"
LIBADD=	pam util
WARNS?=	2

BINOWN=	root
BINMODE=4555
PRECIOUSPROG=

# An ordinary script: SCRIPTSMODE would otherwise be BINMODE, setuid.
SCRIPTS=	sudo.sh
SCRIPTSNAME_sudo.sh=	sudo
SCRIPTSMODE=	555

CONFS=	doas.conf
CONFSMODE=	640
CONFSGRP=	wheel

.include <bsd.prog.mk>
