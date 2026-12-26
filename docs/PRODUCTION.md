# راهنمای Production و انتقال از سرور dev

این راهنما برای سه کار است: آماده کردن یک سرور تازه برای LiveMirror، انتقال کامل از سرور dev فعلی به آن (میرورها، تنظیمات، حساب پنل، هشدارها و گواهی‌ها) بدون قطعی، و نگهداری روزمره.

> پس از هر مرحله، `sudo livemirror doctor` را اجرا کنید. این دستور کل نصب را بررسی می‌کند و برای هر مشکل، دستور رفع آن را هم نشان می‌دهد.

---

## ۱. پیش‌نیازهای سرور

| مورد | توضیح |
|---|---|
| سیستم‌عامل | Ubuntu 20.04+، Debian 11+، AlmaLinux / Rocky / RHEL / CentOS Stream / Oracle Linux 8+ (روی AlmaLinux 9.8 تست شده است) |
| بسته‌ها | `install.sh` خودش نصب می‌کند: nginx، certbot (روی RHEL از EPEL)، و ابزارهای SELinux در صورت نیاز |
| ساعت دقیق | `timedatectl set-ntp true` (chronyd یا systemd-timesyncd). کدهای ورود دومرحله‌ای و اعتبار گواهی‌ها به ساعت درست وابسته‌اند. |
| DNS | دامنه‌ی هر میرور باید به IP همین سرور اشاره کند (تا لحظه‌ی انتقال، به سرور قبلی). |
| فایروال | پورت‌های 80 و 443 برای همه باز باشد. پورت پنل (8686) را فقط برای IPهای مدیریتی باز کنید یا از VPN/تونل استفاده کنید. روی هر Node پورت 8687 هم باید از سمت سرور اصلی در دسترس باشد؛ نصب‌کننده آن را در firewalld و ufw خود سرور باز می‌کند، ولی فایروال بیرونی (مثل فایروال دیتاسنتر) با شماست. |
| دیسک | پوشه‌ی هر میرور روی پارتیشنی با فضای کافی قرار بگیرد. با `quota` و `disk.min_free` می‌توانید جلوی پر شدن دیسک را بگیرید. |

روی سرور prod به Go نیازی نیست: `install.sh` بسته‌ی آماده را از Releases گیت‌هاب دریافت می‌کند.

**تفاوت توزیع‌ها** را `deploy/install.sh` خودش تشخیص می‌دهد: گروه nginx (`nginx` روی RHEL، `www-data` روی Debian/Ubuntu)، مسیر CA bundle، مسیر `nginx` و `systemctl` در sudoers، تایمر تمدید certbot (`certbot-renew.timer`، `certbot.timer` یا snap) و فایروال (firewalld یا ufw).

### فایروال

`install.sh` پورت‌ها را در firewalld یا ufw (اگر فعال باشند) باز می‌کند. برای محدود کردن پنل به IP مدیریتی:

```bash
# ufw (Ubuntu/Debian)
ufw allow from <IP-مدیر> to any port 8686 proto tcp
# firewalld (RHEL)
firewall-cmd --permanent --add-service=http --add-service=https
# پنل فقط از IP مدیریتی:
firewall-cmd --permanent --add-rich-rule='rule family="ipv4" source address="<IP-مدیر>/32" port port="8686" protocol="tcp" accept'
firewall-cmd --reload
```

برای محدود کردن دسترسی در خود پنل هم می‌توانید از `panel.allow` در کانفیگ استفاده کنید.

### تنظیم nginx برای ترافیک بالا

مقادیر پیش‌فرض nginx برای یک سرور فایل پرترافیک کم است. در `/etc/nginx/nginx.conf`:

```nginx
worker_processes auto;
worker_rlimit_nofile 65536;

events {
    worker_connections 8192;
}

http {
    # ...
    sendfile on;
    tcp_nopush on;
    keepalive_timeout 30s;
    # فایل‌هایی که زیاد درخواست می‌شوند، بدون open/stat دوباره سرو می‌شوند.
    # مقدار valid را کوتاه نگه دارید: فایل‌های به‌روزشده با rename جایگزین می‌شوند.
    open_file_cache max=20000 inactive=60s;
    open_file_cache_valid 30s;
    open_file_cache_errors off;
}
```

بعد از تغییر: `nginx -t && systemctl reload nginx`.

---

## ۲. نصب

```bash
bash <(curl -fsSL https://raw.githubusercontent.com/hamedm311/Live-Mirrors/main/install.sh)
```

ابتدا با `--check` فقط پیش‌نیازها را بررسی کنید. نصب‌کننده آدرس پنل را می‌پرسد (IP و پورت، یا دامنه)، بسته‌های لازم را نصب می‌کند و در پایان اطلاعات ورود مدیر را چاپ می‌کند. جزئیات و گزینه‌ها در README آمده است. سپس:

```bash
sudo livemirror doctor
```

در انتقال از dev (بخش ۴)، تا وقتی DNS هنوز به dev اشاره می‌کند، حالت IP را انتخاب کنید (`--ip <IP-prod> --port 8686`). دامنه‌ی پنل همراه با دیتابیس dev منتقل می‌شود.

نصب‌کننده (از طریق `deploy/install.sh`) این کارها را هم انجام می‌دهد:

- یوزر `livemirror`، باینری، دو helper ریشه (`livemirror-cert` و `livemirror-selinux`) و sudoers محدود را نصب می‌کند.
- **`livemirror.socket`** را نصب می‌کند. سوکت اعلان nginx → daemon در اختیار systemd است، پس با ری‌استارت یا ارتقای daemon از بین نمی‌رود و اعلان‌هایی که در این فاصله برسند در صف می‌مانند و از دست نمی‌روند.
- `/etc/sysctl.d/90-livemirror.conf` را نصب می‌کند (`net.unix.max_dgram_qlen = 8192`). جزئیات در بخش ۶ آمده است.
- اگر SELinux فعال باشد، `deploy/selinux/setup.sh` را اجرا می‌کند (بخش ۳).
- در نصب اول، یک رمز تصادفی برای مدیر پنل می‌سازد. اگر بعداً دیتابیس dev را بازگردانی کنید، حساب و رمز dev جایگزین آن می‌شود.

---

## ۳. SELinux (حالت enforcing)

روی سرورهای RHEL/Alma، SELinux به‌طور پیش‌فرض فعال است و باید **فعال بماند**. `deploy/selinux/setup.sh` این تنظیمات را انجام می‌دهد و اجرای دوباره‌اش امن است:

| مورد | دلیل |
|---|---|
| ماژول `livemirror` (`deploy/selinux/livemirror.te`) | nginx (`httpd_t`) اجازه‌ی ارسال datagram به سوکت اعلان را پیدا می‌کند (`unix_dgram_socket sendto` به `unconfined_service_t`). |
| `/run/livemirror(/.*)?` → `httpd_var_run_t` | nginx بتواند فایل سوکت را باز کند. |
| پوشه‌ی هر میرور → `httpd_sys_content_t` | nginx بتواند فایل‌های ذخیره‌شده را سرو کند. |
| `httpd_can_network_connect = on` | nginx در حالت MISS بتواند به مبدأ وصل شود. |

برچسب پوشه‌ی میرورهای جدیدی که از پنل یا CLI ساخته می‌شوند به‌طور خودکار، از طریق helper و sudo، تنظیم می‌شود. اگر میروری را دستی منتقل کردید: `sudo /usr/local/libexec/livemirror/livemirror-selinux label /mnt/<mirror>`.

**توصیه برای اولین راه‌اندازی:** ماژول به‌صورت offline روی policy واقعی targeted (AlmaLinux 9.8) کامپایل و link شده است. ولی چون SELinux روی سرور dev غیرفعال است، اجرای آن در حالت enforcing هنوز تست نشده. پس روی prod:

```bash
sudo setenforce 0                 # موقت: permissive. چیزی بسته نمی‌شود، ولی خطاها ثبت می‌شوند.
sudo livemirror doctor            # شامل تست end-to-end مسیر nginx → daemon است
# کمی ترافیک واقعی (HIT و MISS)، سپس:
sudo ausearch -m avc -ts recent -c nginx      # باید خالی باشد
sudo setenforce 1
sudo livemirror doctor
```

اگر `ausearch` خطایی نشان داد، خروجی `ausearch -m avc -ts recent | audit2allow -m livemirror-extra` را برای من بفرستید.

---

## ۴. انتقال از dev به prod

ترتیب مراحل مهم است. در کل فرایند، سرور dev همچنان سرویس می‌دهد تا DNS عوض شود، و بازگشت به dev همیشه ممکن است.

### ۴.۱ یک روز قبل
TTL رکوردهای DNS دامنه‌های میرور (مثلاً `da.hostbaran.com`) و دامنه‌ی پنل (`lms.hostbaran.com`) را به **300 ثانیه** کاهش دهید.

### ۴.۲ روی سرور dev: گرفتن نسخه‌ها

```bash
sudo livemirror backup                       # → /var/lib/livemirror/db-backups/livemirror-<زمان>.db
# فقط گواهی دامنه‌های میرور و پنل. /etc/letsencrypt روی dev گواهی سایت‌های دیگر را هم دارد و
# نباید به prod منتقل شود، وگرنه certbot روی prod سعی می‌کند آن‌ها را هم تمدید کند.
# دیتابیس به گواهی پنل اشاره می‌کند، پس گواهی lms.hostbaran.com هم باید منتقل شود.
L=etc/letsencrypt; F="$L/accounts"
for D in da.hostbaran.com lms.hostbaran.com; do F="$F $L/live/$D $L/archive/$D $L/renewal/$D.conf"; done
sudo tar -C / -czpf /root/letsencrypt.tgz $F
sudo cp /etc/livemirror/config.json /root/livemirror-config.json
```

فایل‌ها را با `scp` به prod منتقل کنید. **این فایل‌ها محرمانه‌اند**: نسخه‌ی پشتیبان دیتابیس شامل hash رمز پنل، کلید 2FA و توکن‌های کانال‌های هشدار است.

### ۴.۳ روی prod: بازگردانی

```bash
# ۱) گواهی‌ها قبل از دیتابیس: کانفیگ nginx میرورها به این مسیرها اشاره می‌کند
sudo tar -C / -xzpf /root/letsencrypt.tgz
sudo systemctl enable --now certbot-renew.timer

# ۲) کانفیگ را install.sh ساخته است. فقط مقادیری را که روی dev عوض کرده بودید
#    (با /root/livemirror-config.json مقایسه کنید) منتقل کنید و بعد: livemirror config check
sudoedit /etc/livemirror/config.json

# ۳) پوشه‌های میرور (همان مسیرهایی که روی dev بودند)
sudo install -d -o livemirror -g livemirror -m 0755 /mnt/directadmin

# ۴) دیتابیس: میرورها، تنظیمات، حساب پنل، هشدارها، آمار
sudo livemirror restore /root/livemirror-<زمان>.db
```

`restore` ابتدا فایل را اعتبارسنجی می‌کند (integrity check و migration به نسخه‌ی جاری) و فهرست میرورهای داخل آن را نشان می‌دهد. سپس سرویس را متوقف می‌کند، دیتابیس فعلی را کنار می‌گذارد، نسخه‌ی بازگردانی‌شده را جایگزین می‌کند و سرویس را دوباره راه می‌اندازد. daemon در زمان شروع، کانفیگ nginx را از روی دیتابیس می‌سازد.

### ۴.۴ (اختیاری) انتقال فایل‌های ذخیره‌شده
میرور lazy است و بدون انتقال فایل‌ها هم کار می‌کند: فایل‌ها با اولین درخواست دوباره از مبدأ گرفته می‌شوند. برای جلوگیری از هجوم MISS بعد از سوییچ، فایل‌های پرطرفدار را منتقل کنید:

```bash
# روی prod:
sudo rsync -aH --info=progress2 --exclude=.lm-tmp/ dev:/mnt/directadmin/ /mnt/directadmin/
sudo chown -R livemirror:livemirror /mnt/directadmin
sudo livemirror files reconcile directadmin       # فهرست فایل‌ها را با دیسک هماهنگ می‌کند
```

### ۴.۵ تست prod قبل از تغییر DNS

```bash
sudo livemirror doctor          # تنها هشدار قابل‌قبول: «resolves to …, not to this server»
curl -I --resolve da.hostbaran.com:443:<IP-prod> https://da.hostbaran.com/robots.txt
#  → HTTP/1.1 200 و X-LiveMirror-Cache: HIT یا MISS
```

تا وقتی DNS عوض نشده، `https://lms.hostbaran.com/` هنوز به dev می‌رود. در پنل prod (`https://<IP-prod>:8686/`) با همان حساب dev وارد شوید. چون IP عوض شده، اثر انگشت گواهی پنل هم تغییر کرده است. مقدار جدید را با `livemirror panel status` مقایسه کنید. سپس `sudo livemirror panel logout-all` را اجرا کنید تا نشست‌های منتقل‌شده از dev بسته شوند.

**هشدارها:** اگر prod در ایران است، برای کانال تلگرام `api_url` (یک واسط یا relay) یا `proxy` تنظیم کنید و «ارسال آزمایشی» را بزنید.

### ۴.۶ تغییر DNS
رکورد A را به IP سرور prod تغییر دهید. در مدت TTL، هر دو سرور سرویس می‌دهند و هر دو صحیح کار می‌کنند. لاگ‌ها را زیر نظر داشته باشید:

```bash
sudo tail -f /var/log/nginx/livemirror-directadmin.access.log    # روی prod: باید درخواست برسد
sudo livemirror doctor                                            # حالا «resolves to this server»
```

### ۴.۷ بعد از ۲۴–۴۸ ساعت
- تمدید گواهی روی prod را تست کنید: `sudo certbot renew --dry-run`
- روی dev میرور را غیرفعال کنید: `sudo livemirror mirror set directadmin -disable`
- TTL را به مقدار قبلی برگردانید.

### بازگشت (rollback)
تا زمانی که dev را خاموش نکرده‌اید، کافی است رکورد DNS را به IP قبلی برگردانید.

---

## ۵. نگهداری روزمره

| کار | دستور |
|---|---|
| بررسی کامل سلامت | `sudo livemirror doctor` |
| وضعیت مبدأها و گواهی‌ها | `sudo livemirror health` |
| به‌روزرسانی | `sudo livemirror-update` (پشتیبان، نصب، بررسی سلامت و برگشت خودکار در صورت خطا) |
| توقف کامل برای تعمیرات | `sudo systemctl stop livemirror.socket livemirror` |
| شروع دوباره | `sudo systemctl start livemirror.socket livemirror` |
| پشتیبان دستی / فهرست | `sudo livemirror backup` / `sudo livemirror backup list` |
| بازگردانی | `sudo livemirror restore FILE` |
| لاگ daemon | `journalctl -u livemirror -f` |
| لاگ هر میرور | `/var/log/nginx/livemirror-<id>.{access,error}.log` (روزانه rotate، ۱۰ نسخه) |

**توقف سرویس:** اگر فقط `systemctl stop livemirror` را اجرا کنید، با رسیدن اولین درخواست، systemd دوباره سرویس را راه می‌اندازد (socket activation). برای توقف واقعی، هر دو unit را متوقف کنید.

**پشتیبان خودکار:**
- هر ۲۴ ساعت یک نسخه‌ی سازگار از دیتابیس (`VACUUM INTO`) در `/var/lib/livemirror/db-backups/` ذخیره می‌شود و ۷ نسخه‌ی آخر نگه داشته می‌شود. این رفتار با بخش `backup` در کانفیگ تنظیم می‌شود.
- اگر پشتیبان‌گیری شکست بخورد، هشدار `backup_failed` ارسال می‌شود.
- نسخه‌هایی که دستی در همین پوشه گذاشته‌اید (مثل `livemirror.db.pre-phase4`) هرگز پاک نمی‌شوند.
- برای امنیت بیشتر، این پوشه را هم در بکاپ خارج از سرور قرار دهید.

---

## ۶. تست بار (نتایج روی سرور dev)

ابزار تست بار `cmd/lmbench` است و روی سرورها نصب نمی‌شود. دو بخش دارد:
- `lmbench origin`: یک مبدأ مصنوعی محلی که هر حجمی را تولید می‌کند و می‌تواند سرعت را محدود کند.
- `lmbench load`: تولیدکننده‌ی بار که throughput، صدک‌های تأخیر و تفکیک HIT/MISS را گزارش می‌دهد.

تست‌ها روی سرور dev (۶ هسته، ۴ گیگابایت RAM، با سایت‌های دیگر روی همان سرور) اجرا شدند. کلاینت بار و nginx روی یک ماشین بودند و ارتباط از طریق loopback بود. پس اعداد سقف پردازشی را نشان می‌دهند، نه پهنای باند شبکه را.

| سناریو | نتیجه |
|---|---|
| HIT، فایل ۴ کیلوبایتی، ۶۴ اتصال همزمان، ۱۵ ثانیه | **۵۷ تا ۶۷ هزار درخواست در ثانیه**، p99 = ۵ تا ۶ میلی‌ثانیه، صفر خطا |
| HIT، فایل ۱۰ مگابایتی، ۱۶ اتصال همزمان | **۱۵٫۷ گیگابایت در ثانیه** (sendfile). در عمل گلوگاه کارت شبکه است، نه LiveMirror. |
| طوفان MISS: ۳۰۰۰ فایل جدید | ۵۶۰۰ درخواست در ثانیه، همه 200؛ همه در صف قرار گرفتند و ذخیره شدند |
| ۲۰٬۰۰۰ فایل جدید | ۱۴٬۰۰۰ درخواست در ثانیه؛ صف در **۱۴ ثانیه** خالی شد (حدود ۱۴۰۰ فایل در ثانیه)، صفر خطا |
| هجوم همزمان (thundering herd): ۱۰۰ درخواست برای یک فایل ۵۰ مگابایتی | **فقط ۱ دانلود پس‌زمینه**؛ درخواست بعدی HIT |
| حذف LRU با سهمیه‌ی ۱۰۰ مگابایت روی ۹۷۰ مگابایت داده | حدود ۶۶۰۰ فایل در ثانیه حذف شد؛ فایل‌های تازه‌تر از `evict_min_age` (۱۰ دقیقه) محفوظ ماندند |
| API با ۲۶ هزار فایل در فهرست | همه‌ی endpointها زیر ۶۰ میلی‌ثانیه؛ `/metrics` حدود ۴۰ میلی‌ثانیه |
| مصرف daemon در طول تست‌ها | حدود ۴۰ مگابایت RAM و ۳۰٪ از یک هسته در اوج |

**مشکلاتی که تست بار پیدا کرد و رفع شد:**
1. **از دست رفتن اعلان‌ها در ترافیک انفجاری.** صف سوکت datagram کرنل فقط ۵۱۲ پیام جا دارد و در حدود ۶۰ هزار درخواست در ثانیه، ۰٫۰۲۴٪ اعلان‌ها از دست می‌رفت. با `net.unix.max_dgram_qlen=8192` این عدد به **صفر** رسید (۸۶۳٬۱۱۴ از ۸۶۳٬۱۱۴).
2. **از دست رفتن اولین MISS هر worker بعد از ری‌استارت daemon.** با socket activation رفع شد: بعد از ری‌استارت، ۲۰۰۰ از ۲۰۰۰ اعلان رسید.

**محدودیت باقی‌مانده:** وقتی daemon متوقف است (مثلاً حدود ۱ ثانیه در زمان ارتقا)، پیام‌ها در صف کرنل می‌مانند. ولی هر worker در nginx فقط به اندازه‌ی بافر ارسالش (`net.core.wmem_default`، حدود ۲۰۰ کیلوبایت، یعنی تقریباً ۱۵۰ پیام) می‌تواند پیام در انتظار داشته باشد. پیام‌های اضافه از دست می‌روند:
- MISSِ از دست رفته با درخواست بعدی دوباره در صف قرار می‌گیرد.
- HITِ از دست رفته فقط روی آمار و LRU اثر کوچکی دارد.

روی سروری که فقط برای میرور استفاده می‌شود و ترافیک خیلی بالا دارد، می‌توانید این بافر را بزرگ‌تر کنید. این تنظیم روی همه‌ی سوکت‌های غیر TCP سیستم اثر دارد:

```bash
echo 'net.core.wmem_default = 1048576' | sudo tee -a /etc/sysctl.d/90-livemirror.conf && sudo sysctl --system
```

**ویژگی طراحی:** در لحظه‌ی اولین درخواست برای یک فایل جدید، nginx پاسخ را مستقیم از مبدأ stream می‌کند. پس اگر ۱۰۰ نفر همزمان همان فایلِ هنوز ذخیره‌نشده را بخواهند، مبدأ ۱۰۰ درخواست می‌بیند (به‌علاوه‌ی یک دانلود پس‌زمینه). از لحظه‌ای که فایل روی دیسک ذخیره شود، همه از دیسک سرو می‌شوند.

### اجرای دوباره‌ی تست‌ها

```bash
go build -o bin/lmbench ./cmd/lmbench
bin/lmbench origin -listen 127.0.0.1:18080 &          # -rate 20M برای کند کردن
sudo livemirror mirror add -id bench -domain bench.livemirror.test -origin http://127.0.0.1:18080 -root /var/lib/livemirror-bench
bin/lmbench load -url 'http://127.0.0.1/f/4K/hit-%d.bin' -host bench.livemirror.test -n 50 -c 64 -d 15s
bin/lmbench load -url 'http://127.0.0.1/f/64K/miss-%d.bin' -host bench.livemirror.test -n 3000 -seq -c 32
# پاکسازی:
sudo livemirror mirror rm bench && sudo rm -rf /var/lib/livemirror-bench /var/log/nginx/livemirror-bench.*
```
