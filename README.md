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

## ویژگی‌ها

### فاز ۱: هسته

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

### فاز ۲: بازبینی، دیسک، پهنای باند
- **ویرایش کانفیگ nginx هر میرور در پنل** (میرورها ← پیکربندی nginx):
  - قبل از ذخیره، ساختار فایل و بعد کل کانفیگ سرور با `nginx -t` بررسی می‌شود. اگر خطایی باشد، شماره‌ی خط آن نشان داده می‌شود و چیزی تغییر نمی‌کند. دکمه‌ی «بررسی syntax» همین کار را بدون ذخیره انجام می‌دهد.
  - چون این فایل کنار سایت‌های دیگر سرور بارگذاری می‌شود، فقط بلوک `server` با دامنه‌ها، پوشه و پورت‌های همان میرور پذیرفته می‌شود. دستورهایی مثل `include`، `fastcgi_pass` و Lua رد می‌شوند.
  - کانفیگ سفارشی در دیتابیس می‌ماند و با ری‌استارت یا آپدیت از بین نمی‌رود. تا وقتی فعال است، تغییر دامنه، مبدأ و گواهی در تنظیمات میرور خودکار وارد آن نمی‌شود و پنل هشدار می‌دهد. با یک دکمه می‌توان به کانفیگ خودکار برگشت.
- **فایل‌منیجر هر میرور** (میرورها ← فایل‌ها): فایل‌های ذخیره‌شده پوشه‌به‌پوشه نمایش داده می‌شوند و هر پوشه تعداد فایل، حجم و بازدید کل زیرمجموعه‌اش را دارد. مرتب‌سازی با کلیک روی عنوان ستون‌ها است و جستجو همه‌ی زیرپوشه‌های پوشه‌ی باز را می‌گردد. نمای «همه‌ی فایل‌ها» فهرست یکجا را نشان می‌دهد.
- **ثبت HIT:** nginx درخواست‌های HIT را هم گزارش می‌دهد. daemon آن‌ها را در حافظه جمع می‌کند و هر ۱۰ ثانیه یک‌جا در دیتابیس می‌نویسد. از این داده برای LRU و آمار روزانه (`traffic`) استفاده می‌شود.
- **بازبینی (revalidation):**
  - برای هر فایل `next_check_at` نگه داشته می‌شود. مقدار پیش‌فرض بازبینی ۲۴ ساعت است و برای هر میرور یا هر قانون قابل تغییر است.
  - چک با یک GET شرطی (`If-None-Match` و `If-Modified-Since`) همراه با `Range: bytes=0-0` انجام می‌شود. اگر فایل تغییر نکرده باشد، سورس فقط 304 برمی‌گرداند و بدنه‌ای منتقل نمی‌شود.
  - اگر فایل تغییر کرده باشد، یک job از نوع `refresh` ساخته می‌شود. تا وقتی فایل جدید کامل نشده، فایل قبلی سرو می‌شود و بعد به‌صورت اتمیک جایگزین می‌شود.
  - اگر فایل از سورس حذف شده باشد (404)، **نسخه‌ی محلی نگه داشته می‌شود** و فقط در ستون NOTE ثبت می‌شود.
- **قوانین (rules):** اولین قانونی که منطبق شود اعمال می‌شود.
  - `PATTERN:nostore`: فایل همیشه پراکسی می‌شود و هرگز ذخیره نمی‌شود.
  - `PATTERN:6h`: بازه‌ی بازبینی اختصاصی برای فایل‌های منطبق.
  - شکل‌های الگو:
    - `*.txt`: الگو روی نام فایل.
    - `/a/*/x.tgz`: الگو روی کل مسیر (`*` از `/` عبور نمی‌کند).
    - `/latest/`: پیشوند مسیر.
- **سهمیه‌ی دیسک:** برای هر میرور می‌توان سقف حجم گذاشت. از سقف که بگذرد، کم‌استفاده‌ترین فایل‌ها (LRU) حذف می‌شوند تا حجم به ۹۰٪ سقف برگردد. قبل از هر دانلود هم جا رزرو می‌شود. فایلی که از کل سهمیه بزرگ‌تر باشد، failed دائمی می‌گیرد.
- **حداقل فضای آزاد:** روی هر فایل‌سیستم حداقل `max(min_free, min(min_free_percent, max_reserve))` فضا آزاد نگه داشته می‌شود (پیش‌فرض: 2G، ۵٪ و حداکثر 100G؛ بدون سقف، ۵٪ یک دیسک 16TiB می‌شد 820GiB). اگر کمتر شود، اول LRU حذف می‌شود. اگر باز هم جا نبود، دانلود با خطای موقت بعداً دوباره تلاش می‌شود.
- **محافظت از فایل‌ها هنگام حذف:** فایل‌های تازه‌دانلودشده (`evict_min_age`) و فایل‌هایی که در حال دانلودند حذف نمی‌شوند.
- **محدودیت پهنای باند:** یک سقف سراسری (`download.max_bandwidth`) و یک سقف برای هر میرور (`-bandwidth`). این محدودیت فقط روی دانلودهای پس‌زمینه اعمال می‌شود، نه روی MISSهایی که مستقیم به کاربر استریم می‌شوند.
- **لغو job:** در حال اجرا یا در صف. فایل نیمه‌کاره پاک می‌شود.
- **مدیریت فایل‌ها:** لیست با مرتب‌سازی، حذف، refresh یا check فوری، و `reconcile` برای ایندکس کردن فایل‌هایی که از قبل روی دیسک هستند (مثلاً بعد از کپی یک میرور قدیمی).

### فاز ۳: پنل وب
- **آدرس:** `https://<IP-سرور>:8686/`. پنل به‌صورت پیش‌فرض با یک گواهی self-signed اجرا می‌شود که IPهای سرور را پوشش می‌دهد. مرورگر بار اول هشدار می‌دهد. برای اطمینان، اثر انگشت SHA-256 گواهی را با خروجی `livemirror panel status` مقایسه کنید.
- **دامنه‌ی پنل (فعلاً `https://lms.hostbaran.com/`):**
  - با `sudo livemirror panel domain lms.hostbaran.com` تنظیم می‌شود: یک server block در nginx ساخته می‌شود، گواهی Let's Encrypt گرفته می‌شود و HTTP به HTTPS هدایت می‌شود. certbot گواهی را خودکار تمدید می‌کند و monitor انقضای آن را مثل گواهی میرورها زیر نظر دارد.
  - nginx درخواست‌ها را از طریق سوکت `/run/livemirror/panel.sock` به پنل می‌فرستد. فقط گروه nginx به این سوکت دسترسی دارد، پس IP واقعی کاربر (هدر `X-Real-IP`) فقط از همین مسیر پذیرفته می‌شود. قفل ورود، `panel.allow`، نشست‌ها و گزارش ممیزی همان IP واقعی را می‌بینند.
  - آدرس IP:8686 به‌عنوان راه پشتیبان فعال می‌ماند.
- **یک کاربر مدیر:**
  - رمز با bcrypt (cost 12) ذخیره می‌شود.
  - ورود دومرحله‌ای TOTP اختیاری است و با هر برنامه‌ی Authenticator کار می‌کند.
  - بعد از ۵ تلاش ناموفق از یک IP، ورود از آن IP به مدت ۱۵ دقیقه قفل می‌شود.
- **نشست‌ها:**
  - کوکی `HttpOnly`، `Secure` و `SameSite=Strict` است و در دیتابیس فقط hash توکن ذخیره می‌شود.
  - هر نشست ۷ روز اعتبار دارد و بعد از ۱۲ ساعت بیکاری منقضی می‌شود.
  - لیست نشست‌ها قابل مشاهده است و می‌توان هر کدام را بست.
- **امنیت درخواست‌ها:**
  - برای درخواست‌های تغییردهنده، توکن CSRF و بررسی Origin لازم است.
  - CSP سخت‌گیرانه اعمال می‌شود: هیچ اسکریپت یا استایل inline یا خارجی مجاز نیست و همه‌ی فایل‌ها داخل باینری هستند.
  - با `panel.allow` می‌توانید دسترسی را به IP یا رنج مشخصی محدود کنید.
- **صفحه‌ها:**
  - **داشبورد زنده:** درصد تحویل از دیسک، ترافیک امروز، نمودار ۱۴ روزه، دانلودهای در جریان با پیشرفت و سرعت و دکمه‌ی لغو، فضای دیسک و آخرین خطاها.
  - **میرورها:** ساخت و ویرایش همه‌ی تنظیمات، از جمله ویرایشگر قوانین، **مشاهده و ویرایش کانفیگ nginx هر میرور**، حذف، دانلود پیشاپیش، و **صدور گواهی Let's Encrypt با یک کلیک**.
  - **صف دانلود:** فیلتر، جستجو، تلاش دوباره و لغو.
  - **فایل‌ها:** مرتب‌سازی، جستجو، و عملیات گروهی حذف، دانلود دوباره یا بازبینی فوری. همگام‌سازی با دیسک هم از همین صفحه انجام می‌شود.
  - **رویدادها:** لاگ زنده‌ی سرویس.
  - **گزارش ممیزی:** همه‌ی ورودها و تغییرات، همراه با IP.
  - **تنظیمات:** تغییر رمز، 2FA، نشست‌ها و اطلاعات سیستم.
- **صدور SSL:**
  - daemon برای صدور گواهی فقط یک helper ریشه را از طریق sudo اجرا می‌کند: `/usr/local/libexec/livemirror/livemirror-cert`. این helper همه‌ی ورودی‌ها را اعتبارسنجی می‌کند و certbot را با webroot مشترک اجرا می‌کند.
  - تمدید خودکار با certbot انجام می‌شود و hook آن nginx را reload می‌کند.

### فاز ۴: مانیتورینگ، هشدار و Prometheus
- **مانیتور داخلی:** هر چند ثانیه یک بار این موارد را بررسی می‌کند:
  - فضای آزاد دیسک و مصرف سهمیه‌ی هر میرور.
  - تعداد دانلودهای ناموفق در یک بازه‌ی زمانی.
  - انباشت صف: تعداد کارهای منتظر یا مدت انتظار قدیمی‌ترین کار.
  - در دسترس بودن مبدأ با درخواست `HEAD`. فقط خطای شبکه یا پاسخ 5xx خرابی حساب می‌شود.
  - تاریخ انقضای گواهی HTTPS هر میرور.
  - رویدادها: شکست اعمال کانفیگ nginx و ری‌استارت سرویس.
- **هشدارها:**
  - هر قانون قابل روشن یا خاموش کردن است و آستانه‌ها و شدت آن (`info`، `warning` یا `critical`) قابل تنظیم است.
  - **کمبود فضای دیسک** دو آستانه دارد: درصد فضای آزاد و فضای آزاد به گیگابایت. با رسیدن به هر کدام هشدار داده می‌شود و 0 آن آستانه را خاموش می‌کند. برای دیسک‌های بزرگ آستانه‌ی گیگابایتی مناسب‌تر است (۱۰٪ یک دیسک 16TiB می‌شود 1.6TiB).
  - هر هشدار وضعیت دارد: «فعال»، «برطرف شد» یا «رویداد». تاریخچه در دیتابیس ذخیره می‌شود و بعد از ری‌استارت هم حفظ می‌شود.
  - اگر مشکل ادامه پیدا کند، اعلان بعد از `repeat_interval` (پیش‌فرض ۶ ساعت) تکرار می‌شود. با رفع مشکل، پیام «برطرف شد» ارسال می‌شود.
  - می‌توانید اعلان‌ها را برای مدت مشخصی بی‌صدا کنید (۱ ساعت تا ۳۰ روز). در این مدت هشدارها همچنان ثبت می‌شوند و بعد از پایان بی‌صدایی، هشدارهایی که هنوز فعال‌اند اعلام می‌شوند.
- **کانال‌های اعلان:** هر کانال یک «حداقل شدت» دارد. ارسال ناموفق دو بار دیگر تکرار می‌شود (بعد از ۱۰ ثانیه و بعد از ۱ دقیقه) و نتیجه‌ی همه‌ی ارسال‌ها در پنل قابل مشاهده است.
  - **تلگرام:**
    - برای کار به توکن ربات و شناسه‌ی چت نیاز دارد.
    - روی سرورهایی که به `api.telegram.org` دسترسی ندارند (مثلاً سرور prod داخل ایران)، می‌توانید `api_url` را به یک واسط (relay) تغییر دهید یا `proxy` (`http`، `https` یا `socks5`) تعیین کنید.
  - **ایمیل:** از SMTP با `starttls`، `tls` یا `none` و احراز هویت PLAIN پشتیبانی می‌کند.
  - **وب‌هوک:**
    - هر اعلان را به‌صورت `POST` و با بدنه‌ی JSON (`"source":"livemirror"`) ارسال می‌کند. سربرگ‌های دلخواه هم قابل تنظیم است.
    - اگر `secret` تعیین شده باشد، دو سربرگ اضافه می‌شود: `X-LiveMirror-Timestamp` و `X-LiveMirror-Signature: sha256=<HMAC-SHA256(secret, timestamp + "." + body)>`.
- **نگهداری مقادیر محرمانه:**
  - توکن‌ها، رمزها و کلیدها هیچ‌وقت در API، لاگ یا گزارش ممیزی نمایش داده نمی‌شوند و به‌جای آن‌ها `••••••••` برمی‌گردد. اگر همین مقدار را بدون تغییر برگردانید، مقدار ذخیره‌شده حفظ می‌شود.
  - اگر مقصد کانال (سرور، URL، `api_url` یا پروکسی) تغییر کند، باید مقدار محرمانه را دوباره وارد کنید. به این ترتیب یک توکن ذخیره‌شده نمی‌تواند به سرور دیگری فرستاده شود.
- **پنل:**
  - صفحه‌ی جدید **«هشدارها»** چهار بخش دارد: هشدارهای فعال، تاریخچه، کانال‌ها (افزودن یا ویرایش، ارسال آزمایشی، لاگ ارسال‌ها) و قوانین.
  - شمارنده‌ی هشدارهای فعال در منوی کناری نمایش داده می‌شود.
  - هر میرور صفحه‌ی **«آمار»** جداگانه دارد (`#/mirrors/<id>/stats`، از فهرست میرورها یا صفحه‌ی ویرایش): نسبت تحویل از دیسک، ترافیک ۷ تا ۹۰ روز با نمودار و جدول، ترافیک امروز، فایل‌های ذخیره‌شده، صف و دانلودهای در جریان، فضای دیسک، پربازدیدترین و آخرین فایل‌ها و آخرین خطاها.
  - داشبورد بنر هشدارهای فعال و جدول «سلامت مبدأها و گواهی‌ها» را نشان می‌دهد و دکمه‌ی «بررسی اکنون» دارد.
- **Prometheus:**
  - endpoint `http://127.0.0.1:9686/metrics` در دسترس است و `/healthz` برای health check وضعیت دیتابیس را برمی‌گرداند.
  - با بخش `metrics` در کانفیگ می‌توانید آدرس listen را عوض کنید (خالی = خاموش)، bearer `token` تعیین کنید و دسترسی را با لیست IP در `allow` محدود کنید.
  - نمونه‌ی scrape config و alert rule در `deploy/prometheus/` قرار دارد.
  - همه‌ی متریک‌ها برچسب `mirror` دارند. فهرست متریک‌ها:

| متریک | توضیح |
|---|---|
| `livemirror_requests_total{cache}` و `livemirror_response_bytes_total{cache}` | درخواست‌ها و حجم تحویل‌شده، به تفکیک HIT و MISS |
| `livemirror_downloads_total{result}` و `livemirror_download_bytes_total` | دانلودها از مبدأ: کامل، ناموفق، تکرار یا لغو |
| `livemirror_revalidations_total{result}` | بازبینی‌ها: بدون تغییر، تغییرکرده یا خطا |
| `livemirror_jobs{status}`، `livemirror_active_downloads` و `livemirror_download_speed_bytes` | وضعیت صف |
| `livemirror_files`، `livemirror_files_bytes`، `livemirror_disk_quota_bytes` و `livemirror_filesystem_{free,size}_bytes` | فضای ذخیره‌سازی |
| `livemirror_evictions_total` و `livemirror_evicted_bytes_total` | حذف خودکار فایل‌ها (LRU) |
| `livemirror_origin_up` و `livemirror_origin_probe_duration_seconds` | سلامت مبدأ |
| `livemirror_certificate_expiry_timestamp_seconds` | زمان انقضای گواهی |
| `livemirror_alerts_firing{rule,severity}` و `livemirror_alert_notifications_total{channel,result}` | هشدارها و ارسال‌ها |
| `livemirror_last_backup_timestamp_seconds` و `livemirror_last_backup_size_bytes` | زمان و حجم آخرین پشتیبان دیتابیس |
| `livemirror_build_info` و `livemirror_start_time_seconds` | نسخه و زمان شروع سرویس |

### فاز ۵: آماده‌سازی Production
راهنمای کامل در **[docs/PRODUCTION.md](docs/PRODUCTION.md)** است: پیش‌نیازها، فایروال، تنظیم nginx، SELinux، انتقال قدم‌به‌قدم از dev به prod بدون قطعی (همراه با rollback)، نگهداری روزمره و نتایج تست بار.

- **`livemirror doctor`:** کل نصب را بررسی می‌کند. برای هر مشکل، دستور رفع آن را هم نشان می‌دهد و اگر بررسی‌ای شکست بخورد، با کد خروج غیرصفر تمام می‌شود.
  - سرویس‌ها و سوکت، sysctl، sudoers و helperها، `nginx -t` و بارگذاری include.
  - مالکیت پوشه‌ی هر میرور و دسترسی nginx به آن، DNS (آیا به همین سرور اشاره می‌کند؟)، مبدأ و گواهی، تمدید خودکار.
  - **تست end-to-end:** یک درخواست واقعی از nginx عبور داده می‌شود و رسیدن اعلان آن به daemon بررسی می‌شود.
  - SELinux (ماژول، boolean، برچسب‌ها، AVC denialها)، همگامی ساعت، فایروال، هشدارها، پشتیبان‌ها و امنیت پنل.
- **socket activation:** سوکت اعلان در اختیار `livemirror.socket` (systemd) است. ری‌استارت یا ارتقای daemon هیچ اعلانی را از بین نمی‌برد و پیام‌ها در صف می‌مانند.
- **پشتیبان خودکار دیتابیس:**
  - هر ۲۴ ساعت با `VACUUM INTO` انجام می‌شود و ۷ نسخه نگه داشته می‌شود. اگر شکست بخورد، هشدار `backup_failed` ارسال می‌شود.
  - دستورها: `livemirror backup [list]` و `livemirror restore FILE` (با اعتبارسنجی، migration و نگه داشتن نسخه‌ی فعلی).
  - در صفحه‌ی تنظیمات پنل هم یک کارت پشتیبان اضافه شده است.
- **SELinux:**
  - ماژول policy (`deploy/selinux/livemirror.te`) و اسکریپت `setup.sh` اضافه شده‌اند. برچسب پوشه‌ی میرورهای جدید به‌طور خودکار تنظیم می‌شود (helper `livemirror-selinux`).
  - ماژول روی policy واقعی AlmaLinux 9 کامپایل و link شده است. چون SELinux روی سرور dev غیرفعال است، اجرای اول روی prod را در حالت permissive انجام دهید (جزئیات در راهنما).
- **کرنل:** `net.unix.max_dgram_qlen=8192`. در ترافیک انفجاری، صف پیش‌فرض ۵۱۲ پیامی پر می‌شد و اعلان‌ها از دست می‌رفتند.
- **ابزار تست بار `cmd/lmbench`:** شامل یک مبدأ مصنوعی و یک تولیدکننده‌ی بار است. نتایج روی dev:
  - حدود ۶۰ هزار HIT در ثانیه با p99 حدود ۵ میلی‌ثانیه.
  - ۲۰ هزار MISS در ۱۴ ثانیه دانلود و ذخیره شد.
  - ۱۰۰ درخواست همزمان برای یک فایل فقط ۱ دانلود ایجاد کرد.

### احراز هویت مبدأ با توکن (اختیاری، per-mirror)
بعضی مبدأها (CloudLinux / TuxCare مثل `repo.alt.tuxcare.com`) فایل‌ها را فقط وقتی می‌دهند که یک توکن کوتاه‌عمر داخل مسیر باشد:

    https://repo.alt.tuxcare.com/alt-php-els/<TOKEN>/rpm/el/10/.../x.rpm

این یک امکان **اختیاری و فقط برای همان میرور** است (برای بقیهٔ میرورها هیچ تغییری نمی‌کند). وقتی روشن شود:
- توکنی که کاربر در آدرس می‌فرستد **نادیده گرفته و حذف** می‌شود؛ پس فایل بدون توکن در مسیر کش می‌شود (پوشه هیچ‌وقت به نام توکن ساخته نمی‌شود). کاربر می‌تواند هر توکنی (یا توکن منقضی) بفرستد.
- **تشخیص توکن (پیشوندها اختیاری):** اگر فهرست پیشوندها را **خالی** بگذارید، میرور در حالت خودکار قطعهٔ یک جایگاه ثابت مسیر (پیش‌فرض: قطعهٔ دوم، یعنی `/<محصول>/<توکن>/…`) را توکن می‌داند، **هر مقداری که باشد**؛ پس برای مبدأهایی مثل TuxCare با چند ریپو (`alt-php-els`، `alt-ruby-els`، …) نیازی به فهرست‌کردن هیچ‌کدام نیست. محصولاتی که مبدأ بدون توکن می‌دهد (مثل `alt-common`) هم خودکار شناسایی می‌شوند: میرور یک بار مسیر را همان‌طور که کاربر فرستاده بدون توکن از مبدأ می‌پرسد؛ اگر 401/403 گرفت آن محصول توکن‌دار است، وگرنه عمومی است و مسیرش دست نمی‌خورد. نتیجه چند ساعت در حافظه می‌ماند. می‌توانید این محصولات را در «مسیرهای عمومی بدون توکن» از قبل هم مشخص کنید. در حالت پیشوندی، هر مسیری بیرون از پیشوندها بدون توکن گرفته می‌شود. کلاینت‌هایی که توکن را به‌جای مسیر با HTTP Basic می‌فرستند (`https://<توکن>:@mirror/alt-php-els/rpm/…`، مسیر بدون توکن) هم پشتیبانی می‌شوند و همان فایل کش‌شده را می‌گیرند.
- miss به **خود daemon** می‌رود؛ daemon توکن معتبر جاری خودتان را درج می‌کند، از مبدأ می‌گیرد (ریدایرکت را هم دنبال می‌کند)، هم‌زمان به کاربر می‌دهد و در پس‌زمینه زیر مسیر بدون‌توکن ذخیره می‌کند. HITها مثل همیشه مستقیم از دیسک توسط nginx سرو می‌شوند.
- توکن از روی **license.key** ساخته می‌شود: daemon یک **برنامهٔ کمکی** را اجرا می‌کند که توکن (JWT) را چاپ می‌کند، `exp` آن را می‌خواند و کمی قبل از انقضا خودکار تازه می‌کند. کلید لایسنس در پنل تنظیم می‌شود (فقط نوشتنی؛ هیچ‌وقت در API، لاگ یا پیکربندی nginx نمایش داده نمی‌شود) و از طریق محیط به برنامهٔ کمکی داده می‌شود. کلید را هر وقت خواستید در پنل عوض کنید.
- برنامه‌های کمکی در `/opt/livemirror/token-helpers/` قرار می‌گیرند (فقط root می‌تواند آن‌جا فایل بگذارد؛ ادمین پنل فقط می‌تواند یکی را انتخاب کند). قرارداد و نمونه در **[deploy/token-helpers/README.md](deploy/token-helpers/README.md)**.
- تنظیم در پنل: صفحهٔ ویرایش میرور ← کارت **«احراز هویت مبدأ (توکن)»** (پیشوندهای مسیر (اختیاری؛ خالی = تشخیص خودکار)، برنامهٔ کمکی، کلید لایسنس). `livemirror doctor` هم آماده بودن توکن را بررسی می‌کند.

## نصب و ارتقا

### نصب روی سرور جدید (یک دستور)

```bash
bash <(curl -fsSL https://raw.githubusercontent.com/hamedm311/Live-Mirrors/main/install.sh)
```

با کاربر root اجرا کنید (یا ابتدا `sudo -i`). سیستم‌عامل‌های پشتیبانی‌شده، روی x86_64 یا aarch64:
- **Ubuntu** 20.04، 22.04 و 24.04 و **Debian** 11 و 12 (با apt، ufw، و گروه `www-data` برای nginx)
- **AlmaLinux، Rocky، RHEL، CentOS Stream و Oracle Linux** نسخه‌ی ۸ به بالا (با dnf و EPEL، firewalld، SELinux، و گروه `nginx`)

نصب‌کننده این مراحل را انجام می‌دهد:
1. **بررسی پیش‌نیازها:** سیستم‌عامل، معماری، systemd، حافظه و دیسک، دسترسی به GitHub، آزاد بودن پورت‌های 80 و 443، سالم بودن کانفیگ فعلی nginx، SELinux و AppArmor، همگامی ساعت و فایروال (firewalld یا ufw). اگر شرطی برقرار نباشد، دلیلش را می‌گوید و هیچ تغییری نمی‌دهد.
2. **پرسیدن آدرس پنل:**
   - IP و پورت: `https://IP:PORT/` با گواهی self-signed.
   - دامنه: `https://DOMAIN/` با گواهی رایگان Let's Encrypt. بررسی می‌کند که دامنه به همین سرور اشاره کند و یک ایمیل اختیاری برای Let's Encrypt می‌گیرد.
3. **نصب بسته‌ها:** nginx (اگر نصب نباشد، همراه با تنظیم `worker_connections`)، certbot (از apt، یا EPEL روی RHEL) و ابزارهای SELinux در صورت نیاز.
4. **دریافت آخرین نسخه** از Releases گیت‌هاب و بررسی checksum آن. نیازی به Go نیست. اگر هنوز release منتشر نشده باشد، از سورس build می‌کند.
5. **نصب و راه‌اندازی:** سرویس، باز کردن پورت‌ها در firewalld یا ufw و گرفتن گواهی دامنه‌ی پنل.
6. **بررسی نهایی و چاپ اطلاعات:** `livemirror doctor` را اجرا می‌کند و در پایان آدرس پنل، نام کاربری و رمز مدیر را چاپ می‌کند.

گزینه‌ها برای نصب بدون سؤال یا حالت‌های خاص:

```bash
bash install.sh --check                                   # فقط بررسی پیش‌نیازها، بدون هیچ تغییری
bash install.sh --domain panel.example.com --email me@example.com --yes
bash install.sh --ip 1.2.3.4 --port 8686 --yes
bash install.sh --package livemirror_v1.0.0_linux_amd64.tar.gz   # سرور بدون دسترسی به GitHub
bash install.sh --version v1.0.0                          # یک نسخه‌ی مشخص
```

در حالت دامنه، پنل روی IP:port در دسترس عموم نیست و فقط روی `127.0.0.1:8686` گوش می‌دهد. اگر گرفتن گواهی ناموفق باشد، از طریق تونل SSH به آن وصل شوید (`ssh -L 8686:127.0.0.1:8686 root@SERVER`).

### به‌روزرسانی

```bash
sudo livemirror-update            # آخرین نسخه
sudo livemirror-update --check    # فقط بررسی وجود نسخه‌ی جدید (کد خروج 10 یعنی نسخه‌ی جدید هست)
sudo livemirror-update --version v1.2.0   # نسخه‌ی مشخص، از جمله برگشت به نسخه‌ی قبلی
sudo livemirror-update --package FILE     # سرور بدون دسترسی به GitHub
```

اسکریپت به‌روزرسانی این مراحل را انجام می‌دهد:
1. نسخه‌ی جدید را دانلود می‌کند و checksum آن را بررسی می‌کند.
2. سازگاری کانفیگ فعلی را با نسخه‌ی جدید بررسی می‌کند.
3. از دیتابیس پشتیبان می‌گیرد و نسخه‌ی فعلی را کنار می‌گذارد.
4. نسخه‌ی جدید را نصب می‌کند و سلامتش را بررسی می‌کند.
5. اگر نسخه‌ی جدید بالا نیاید، **خودکار** باینری، فایل‌های سیستمی و دیتابیس قبلی را برمی‌گرداند.

۳ نسخه‌ی آخر در `/opt/livemirror/releases/` نگه داشته می‌شوند. همین اسکریپت به‌صورت `update.sh` در ریشه‌ی مخزن هم هست.

### انتشار نسخه‌ی جدید (برای توسعه‌دهنده)

```bash
git tag v1.0.0 && git push origin v1.0.0
```

GitHub Actions (`.github/workflows/release.yml`) تست‌ها را اجرا می‌کند و بسته‌های linux amd64/arm64 را همراه با `SHA256SUMS` در Releases منتشر می‌کند. سرورها با `livemirror-update` آن را دریافت می‌کنند. برای ساخت دستی بسته: `scripts/package.sh v1.0.0 amd64`.

### نصب دستی از سورس (توسعه)

```bash
make build          # نیاز به Go 1.27+
sudo ./deploy/install.sh bin/livemirror
```

`deploy/install.sh` نصب‌کننده‌ی سطح پایین است و `install.sh` و `update.sh` هم از آن استفاده می‌کنند. اجرای دوباره‌اش امن است. این کارها را انجام می‌دهد:

- یوزر سیستمی `livemirror` را می‌سازد و عضو گروه `nginx` می‌کند.
- باینری را در `/usr/local/bin/livemirror` و `livemirror-update` را در `/usr/local/sbin/` نصب می‌کند.
- فایل‌های `/etc/livemirror/config.json`، `/etc/sudoers.d/livemirror` (فقط `nginx -t`، `systemctl reload nginx` و helperها)، `/etc/nginx/conf.d/livemirror.conf` و سرویس systemd `livemirror` را نصب می‌کند.
- در نصب اول یک رمز تصادفی برای مدیر پنل (`admin`) می‌سازد و آن را در `/root/livemirror-panel-credentials.txt` هم ذخیره می‌کند. بعد از اولین ورود، رمز را عوض کنید و این فایل را پاک کنید.

### پنل از خط فرمان

```bash
sudo livemirror panel status                 # آدرس، اثر انگشت گواهی، وضعیت 2FA و نشست‌ها
sudo livemirror panel passwd [-user NAME]    # تعیین یا بازیابی رمز (همه‌ی نشست‌ها بسته می‌شوند)
sudo livemirror panel totp-disable           # اگر گوشی گم شد
sudo livemirror panel logout-all
sudo livemirror panel domain lms.hostbaran.com  # پنل روی https://دامنه/ با گواهی Let's Encrypt
sudo livemirror panel domain                    # وضعیت دامنه و انقضای گواهی؛ با -remove حذف می‌شود
sudo livemirror mirror cert directadmin issue   # صدور گواهی از خط فرمان
```

بخش `panel` در کانفیگ:
- `listen` (پیش‌فرض `:8686`).
- `tls`: یکی از `self-signed`، `files` (همراه با `tls_cert` و `tls_key`) یا `off`.
- `allow`: لیست IP یا CIDR.
- `session_ttl` و `idle_timeout`.
- `proxy_socket` (پیش‌فرض `/run/livemirror/panel.sock`): سوکتی که nginx برای دامنه‌ی پنل به آن وصل می‌شود. مقدار خالی، دامنه‌ی پنل را غیرفعال می‌کند.

بخش `certs`:
- `email`: ایمیل اختیاری برای Let's Encrypt.

### لاگ درخواست‌ها

صفحهٔ «لاگ درخواست‌ها» در پنل همهٔ درخواست‌های کاربران به همهٔ میرورها را زنده نشان می‌دهد: زمان، آی‌پی، میرور، مسیر، وضعیت و این‌که پاسخ از دیسک همین سرور (**لوکال**) بوده یا از **مبدأ**. فیلتر آی‌پی (کامل یا ابتدای آن)، میرور، منبع پاسخ، وضعیت (کد، 4xx/5xx، موفق یا خطا) و مسیر با هم ترکیب می‌شوند.

- در فایل جداگانهٔ `/var/lib/livemirror/requests.db` نگه داشته می‌شود و در پشتیبان دیتابیس نیست.
- مدت و سقف نگه‌داری در `config.json`: بخش `request_log` با `retention` (پیش‌فرض `336h` یعنی ۱۴ روز؛ `0` خاموش) و `max_rows` (پیش‌فرض ۲ میلیون، حدود ۳۰۰ مگابایت).
- هنگام نصب، لاگ‌های موجود nginx یک بار وارد می‌شوند (`sudo livemirror requests import`، حداکثر ۵۰۰ هزار درخواست آخر).
- توکن‌های داخل مسیر ذخیره نمی‌شوند.

### عملیات

```bash
sudo livemirror doctor                 # بررسی کامل نصب (قبل و بعد از هر تغییر مهم)
sudo livemirror backup                 # پشتیبان فوری؛ backup list برای فهرست
sudo livemirror restore FILE           # بازگردانی (سرویس چند ثانیه متوقف می‌شود)
sudo systemctl stop livemirror.socket livemirror    # توقف کامل (فقط service کافی نیست)
```

### هشدار و سلامت از خط فرمان

```bash
sudo livemirror health                 # وضعیت مبدأها و گواهی‌ها (health check = بررسی فوری)
sudo livemirror alerts                 # هشدارهای فعال؛ alerts history برای همه
sudo livemirror alerts channels
sudo livemirror alerts test telegram-1 # ارسال پیام آزمایشی
sudo livemirror alerts deliveries -channel telegram-1
sudo livemirror alerts mute 6h         # بی‌صدا کردن اعلان‌ها؛ alerts unmute برای لغو
sudo livemirror alerts config get > alerts.json   # مقادیر محرمانه به‌صورت ماسک‌شده
sudo livemirror alerts config set alerts.json
```

نمونه‌ی یک کانال تلگرام در `alerts.json`:

```json
{"id": "telegram-1", "name": "مدیران", "type": "telegram", "enabled": true, "min_severity": "warning",
 "bot_token": "123456:ABC...", "chat_id": "-1001234567890", "proxy": "socks5://127.0.0.1:1080"}
```

## استفاده

```bash
sudo livemirror mirror add -id directadmin -domain directadmin.hostbaran.com \
     -origin https://files.directadmin.com -root /mnt/directadmin
sudo livemirror mirror list
sudo livemirror mirror set directadmin -concurrency 4 -max-size 5G
sudo livemirror mirror set directadmin -tls-cert /etc/letsencrypt/live/directadmin.hostbaran.com/fullchain.pem \
                                       -tls-key  /etc/letsencrypt/live/directadmin.hostbaran.com/privkey.pem
sudo livemirror mirror set directadmin -revalidate 24h -quota 50G -bandwidth 20M
sudo livemirror mirror set directadmin -rule '*.txt:10m' -rule '/latest/:nostore'   # جایگزین کل لیست قوانین
sudo livemirror mirror set directadmin -clear-rules
sudo livemirror mirror set directadmin -disable      # حذف server block
sudo livemirror mirror rm directadmin                # فایل‌های روی دیسک حذف نمی‌شوند

sudo livemirror prefetch directadmin /services/ioncube_14.4.0/ioncube_loaders_lin_aarch64.tar.gz
sudo livemirror jobs -status failed
sudo livemirror jobs retry 12
sudo livemirror jobs cancel 13
sudo livemirror active
sudo livemirror stats

sudo livemirror files -mirror directadmin -sort lru        # recent|lru|size|hits|check|path
sudo livemirror files rm directadmin /services/x.tgz
sudo livemirror files refresh -check directadmin /services/x.tgz   # فقط بازبینی فوری
sudo livemirror files refresh directadmin /services/x.tgz          # دانلود دوباره
sudo livemirror files reconcile directadmin
sudo livemirror disk
sudo livemirror traffic -days 30
sudo livemirror nginx preview directadmin
sudo livemirror nginx apply -force
```

همه‌ی دستورها با `-json` خروجی JSON می‌دهند. اگر روت میرور وجود نداشته باشد، `mirror add` آن را می‌سازد و به یوزر `livemirror` می‌دهد.

### SSL با certbot

ساده‌ترین راه، دکمه‌ی «صدور گواهی» در صفحه‌ی میرور پنل یا دستور `livemirror mirror cert <id> issue` است. برای اجرای دستی، از webroot مشترک استفاده می‌شود، که مسیر `/.well-known/acme-challenge/` در همه‌ی میرورها به آن اشاره می‌کند:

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
| `/etc/nginx/livemirror/sites/<id>.conf` | server block تولیدشده. **دستی ویرایش نکنید؛** از پنل ویرایش کنید. |
| `/etc/nginx/conf.d/livemirror.conf` | log_format و map مشترک |
| `/run/livemirror/notify.sock` | اعلان درخواست‌ها از nginx به daemon (در اختیار `livemirror.socket`، گروه nginx، ‎0660) |
| `/etc/sysctl.d/90-livemirror.conf` | صف سوکت datagram (`net.unix.max_dgram_qlen`) |
| `/var/lib/livemirror/db-backups/` | پشتیبان‌های دیتابیس (`livemirror-<UTC>.db`) |
| `/usr/local/libexec/livemirror/livemirror-selinux` | helper برچسب SELinux پوشه‌ی میرورها |
| `/opt/livemirror/releases/<نسخه>` و `current` | نسخه‌های نصب‌شده (۳ نسخه‌ی آخر) |
| `/etc/livemirror/install.env` | منبع و نسخه‌ی نصب (برای `livemirror-update`) |
| `/run/livemirror/admin.sock` | API مدیریتی برای CLI (فقط root و livemirror) |
| `/run/livemirror/panel.sock` | پنل برای nginx (دامنه‌ی پنل؛ گروه nginx، ‎0660) |
| `/etc/nginx/livemirror/sites/_panel.conf` | server block دامنه‌ی پنل (تولیدشده) |
| `/var/log/nginx/livemirror-panel.{access,error}.log` | لاگ دامنه‌ی پنل |
| `/var/lib/livemirror/panel-tls/` | گواهی self-signed پنل |
| `/usr/local/libexec/livemirror/livemirror-cert` | helper صدور گواهی (اجرا با sudo) |
| `<root>/.lm-tmp/` | دانلودهای نیمه‌کاره |
| `/var/log/nginx/livemirror-<id>.{access,error}.log` | لاگ هر میرور. ستون `cache=HIT/MISS` را دارد. |
| `http://127.0.0.1:9686/metrics` | متریک‌های Prometheus (و `/healthz`) |
| `journalctl -u livemirror` | لاگ JSON خود daemon |

## نکات عملیاتی

- **ری‌استارت daemon:** سوکت در اختیار systemd است، پس اعلان‌ها در زمان ری‌استارت از دست نمی‌روند. فقط اگر یک worker در nginx در همان فاصله‌ی کوتاه بیش از حدود ۱۵۰ درخواست ثبت کند، اعلان‌های اضافه از دست می‌روند (جزئیات در docs/PRODUCTION.md).
- **فایل‌های بدون بازبینی:** برای فایلی که بازبینی‌اش `0` است، `files refresh -check` عملاً کاری نمی‌کند. برای گرفتن نسخه‌ی تازه از `files refresh` استفاده کنید.
- **بکاپ دیتابیس:** هر روز به‌طور خودکار گرفته می‌شود. قبل از ارتقا هم `livemirror backup` را اجرا کنید. migrationها خودکار اجرا می‌شوند.

## تست

```bash
make test     # تست‌های واحد
make race     # همراه با race detector
```

## نقشه‌ی راه

- [x] **فاز ۱:** هسته (nginx، صف، Worker، CLI، نصب)
- [x] **فاز ۲:** بازبینی فایل‌های تغییرکرده، قوانین، سهمیه و LRU، حداقل فضای آزاد، پهنای باند، لغو job، آمار روزانه
- [x] **فاز ۳:** پنل وب روی IP:Port با ورود امن، داشبورد زنده، مدیریت میرورها، صف و فایل‌ها، و صدور SSL
- [x] **فاز ۴:** مانیتورینگ و هشدار قابل تنظیم (تلگرام، ایمیل یا وب‌هوک) و Prometheus
- [x] **فاز ۵:** آماده‌سازی prod: doctor، socket activation، پشتیبان خودکار، SELinux، تست بار و راهنمای انتقال
