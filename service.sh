#!/bin/sh
# Schwung module service entry point. The manager runs this with the module
# folder as the working directory and SCHWUNG_MODULE_DIR set; exec keeps the
# same PID so the manager still tracks the daemon.
exec "$SCHWUNG_MODULE_DIR/mp3d"
