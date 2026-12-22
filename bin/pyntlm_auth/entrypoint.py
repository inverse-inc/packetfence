import os
import time
from threading import Thread

import pymysql
from flask import Flask, g

import config_loader
import global_vars
import handlers

import t_health_checker
import t_async_job
import log

app = Flask(__name__)

time.sleep(1)
worker_pid = os.getpid()
master_pid = os.getppid()

config_loader.cleanup_machine_account_binding()

while True:
    m = config_loader.bind_machine_account(worker_pid)
    if m is not None:
        global_vars.s_bind_account = m
        break

    log.warning(f"failed to bind machine account: no available accounts, retrying.")
    time.sleep(1)

config_loader.reload_worker_config()
log.info(f"successfully registered with machine account '{m}', ready to handle requests.")

flask_jobs = (
    Thread(target=t_async_job.async_auth, daemon=False, args=(global_vars.s_worker,)),
    Thread(target=t_async_job.async_test, daemon=False, args=(global_vars.s_worker,)),
    Thread(target=t_health_checker.health_check, daemon=True, args=(global_vars.s_worker,))
)

for job in flask_jobs:
    job.start()

for i in range(1):
    if not global_vars.c_nt_key_cache_enabled:
        break

    c_db_port, err = config_loader.get_int_value(global_vars.c_db_port)
    if err is not None:
        global_vars.c_nt_key_cache_enabled = False
        break

    # pymysql directly: flask-mysql is unmaintained and needs Flask < 3
    db_connect_args = {k: v for k, v in {
        'host': global_vars.c_db_host,
        'port': int(global_vars.c_db_port),
        'user': global_vars.c_db_user,
        'password': global_vars.c_db_pass,
        'db': global_vars.c_db,
        'charset': 'utf8mb4',
        'unix_socket': global_vars.c_db_unix_socket,
    }.items() if v}
    db_connect_args.update(use_unicode=True, autocommit=True, cursorclass=pymysql.cursors.DictCursor)


    @app.before_request
    def before_request():
        try:
            g.db_conn = pymysql.connect(**db_connect_args)
            g.db = g.db_conn.cursor()
        except Exception as e:
            e_code = e.args[0]
            e_msg = str(e)
            log.warning(f"error while init database: {e_code}, {e_msg}. Started without NT Key cache capability.")


    @app.teardown_request
    def teardown_request(exception=None):
        if hasattr(g, 'db'):
            g.db.close()
        if hasattr(g, 'db_conn') and g.db_conn.open:
            g.db_conn.close()

app.route('/ntlm/auth', methods=['POST'])(handlers.ntlm_auth_handler)
app.route('/ntlm/expire', methods=['POST'])(handlers.ntlm_expire_handler)
app.route('/event/report', methods=['POST'])(handlers.event_report_handler)
app.route('/ntlm/connect', methods=['GET'])(handlers.ntlm_connect_handler)
app.route('/ntlm/connect', methods=['POST'])(handlers.ntlm_connect_handler_with_password)
app.route('/ping', methods=['GET'])(handlers.ping_handler)

if __name__ == '__main__':
    app.run()
