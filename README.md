# LiveMirror

میرور هوشمند Pull-through: درخواست اول هر فایل همان لحظه از سورس به کاربر **استریم** می‌شود و هم‌زمان در صف دانلود قرار می‌گیرد. از درخواست بعدی به بعد، فایل مستقیم از دیسک تحویل داده می‌شود.

```
کاربر ──► nginx ── try_files: فایل روی دیسک هست؟ ── بله ──► HIT (sendfile از دیسک)
                     │
                     └─ نه ──► @livemirror_origin
                                ├─ proxy_pass استریم به سورس ──► کاربر (MISS)
                                └─ اگر سورس 200/206/304 داد: یک datagram به
                                   /run/livemirror/notify.sock
                                              │
                          livemirror (Go) ◄───┘
                          صف SQLite (یک ردیف برای هر فایل، بدون دانلود تکراری)
                          Worker: دانلود به ‎.lm-tmp/*.part ← Resume ← بررسی حجم
                                  ← mtime = Last-Modified ← rename اتمیک
```

## ویژگی‌های فاز ۱

- **HIT** مستقیم توسط nginx سرو می‌شود و برنامه در مسیر آن نیست. `Last-Modified` و `ETag` با سورس یکسان می‌ماند.
- **MISS** بلافاصله استریم می‌شود. Range، HEAD و درخواست‌های شرطی هم کار می‌کنند.
- اعلان MISS غیرهمزمان است: اگر daemon خاموش باشد، کاربر باز هم فایل را می‌گیرد و فقط آن اعلان از دست می‌رود.
- اگر هم‌زمان N درخواست برای یک فایل برسد، فقط **یک** دانلود انجام می‌شود (UNIQUE در دیتابیس، به‌اضافه‌ی فیلتر انفجار ۵ ثانیه‌ای).
- فایل نیمه‌کاره هرگز در مسیر نهایی دیده نمی‌شود. Resume با `Range` و `If-Range` انجام می‌شود و بعد از ری‌استارت هم کار می‌کند.
- **خطاهای موقت** (مثل 5xx، 429، قطعی شبکه و توقف انتقال) با تأخیر 30s، 2m، 10m، 30m و 1h دوباره تلاش می‌شوند.
- **خطاهای دائمی** (404، 403، 410 و عبور از سقف حجم) نشان failed می‌گیرند. Negative cache جلوی تکرار آن‌ها را به مدت `negative_ttl` می‌گیرد.
- **لیست پوشه‌ها** (URLهای ختم‌شده به `/`) فقط پراکسی می‌شوند و ذخیره نمی‌شوند.
- **امنیت:**
  - فقط GET و HEAD پذیرفته می‌شوند.
  - Path traversal (`..` و `%2e`) با کد 400 رد می‌شود.
  - `/.lm-tmp/` با کد 404 رد می‌شود.
  - پراکسی فقط به سورسِ تعریف‌شده‌ی هر میرور انجام می‌شود.
  - Cookie و Authorization به سورس فرستاده نمی‌شوند.
- **کانفیگ nginx تراکنشی است:** بکاپ، نوشتن، `nginx -t`، reload و در صورت خطا Rollback خودکار.

## نصب و ارتقا

```bash
make build          # نیاز به Go 1.27+
sudo ./deploy/install.sh bin/livemirror
```

اسکریپت نصب idempotent است و برای ارتقا هم کافی است دوباره اجرا شود. این کارها را انجام می‌دهد:

- یوزر سیستمی `livemirror` را می‌سازد و عضو گروه `nginx` می‌کند.
- باینری را در `/usr/local/bin/livemirror` نصب می‌کند.
- فایل‌های `/etc/livemirror/config.json`، `/etc/sudoers.d/livemirror` (فقط `nginx -t` و `systemctl reload nginx`)، `/etc/nginx/conf.d/livemirror.conf` و سرویس systemd `livemirror` را نصب می‌کند.

## استفاده

```bash
sudo livemirror mirror add -id directadmin -domain directadmin.hostbaran.com \
     -origin https://files.directadmin.com -root /mnt/directadmin
sudo livemirror mirror list
sudo livemirror mirror set directadmin -concurrency 4 -max-size 5G
sudo livemirror mirror set directadmin -tls-cert /etc/letsencrypt/live/directadmin.hostbaran.com/fullchain.pem \
                                       -tls-key  /etc/letsencrypt/live/directadmin.hostbaran.com/privkey.pem
sudo livemirror mirror set directadmin -disable      # حذف server block
sudo livemirror mirror rm directadmin                # فایل‌های روی دیسک حذف نمی‌شوند

sudo livemirror prefetch directadmin /services/ioncube_14.4.0/ioncube_loaders_lin_aarch64.tar.gz
sudo livemirror jobs -status failed
sudo livemirror jobs retry 12
sudo livemirror active
sudo livemirror stats
sudo livemirror nginx preview directadmin
sudo livemirror nginx apply -force
```

همه‌ی دستورها با `-json` خروجی JSON می‌دهند. اگر روت میرور وجود نداشته باشد، `mirror add` آن را می‌سازد و به یوزر `livemirror` می‌دهد.

### SSL با certbot

از webroot مشترک استفاده می‌شود، که مسیر `/.well-known/acme-challenge/` در همه‌ی میرورها به آن اشاره می‌کند:

```bash
sudo certbot certonly --webroot -w /var/www/livemirror-acme -d directadmin.hostbaran.com
sudo livemirror mirror set directadmin -tls-cert ... -tls-key ...
```

برای تمدید خودکار، hook زیر را تنظیم کنید: `--deploy-hook "systemctl reload nginx"`.

## مسیرها

| مسیر | توضیح |
|---|---|
| `/etc/livemirror/config.json` | تنظیمات daemon (نمونه: `deploy/config.example.json`) |
| `/var/lib/livemirror/livemirror.db` | دیتابیس SQLite (میرورها، صف، فایل‌ها) |
| `/var/lib/livemirror/nginx-backups/` | بکاپ کانفیگ‌ها قبل از هر تغییر |
| `/etc/nginx/livemirror/sites/<id>.conf` | server block تولیدشده. **دستی ویرایش نکنید.** |
| `/etc/nginx/conf.d/livemirror.conf` | log_format و map مشترک |
| `/run/livemirror/notify.sock` | اعلان MISS از nginx به daemon (گروه nginx، ‎0660) |
| `/run/livemirror/admin.sock` | API مدیریتی که CLI و پنل آینده از آن استفاده می‌کنند |
| `<root>/.lm-tmp/` | دانلودهای نیمه‌کاره |
| `/var/log/nginx/livemirror-<id>.{access,error}.log` | لاگ هر میرور. ستون `cache=HIT/MISS` را دارد. |
| `journalctl -u livemirror` | لاگ JSON خود daemon |

## تست

```bash
make test     # تست‌های واحد
make race     # همراه با race detector
```

## نقشه‌ی راه

- [x] **فاز ۱:** هسته (nginx، صف، Worker، CLI، نصب)
- [ ] **فاز ۲:** بازبینی فایل‌های تغییرکرده (TTL و ETag)، سهمیه و پاک‌سازی LRU دیسک، محدودیت پهنای باند، لغو job
- [ ] **فاز ۳:** پنل وب روی IP:Port با ورود امن، داشبورد زنده، مدیریت میرورها، صف و فایل‌ها، و صدور SSL
- [ ] **فاز ۴:** مانیتورینگ و هشدار قابل تنظیم (تلگرام، ایمیل یا وب‌هوک) و Prometheus
- [ ] **فاز ۵:** آماده‌سازی prod (SELinux، تست بار، مستندات انتقال)
