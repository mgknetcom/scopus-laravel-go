# Scopus за Laravel Go

[English](README.md)

Пакет за [Laravel Go](https://github.com/laravel/go-framework) за авторски профили, метрики, откриване на публикации и предложения за авторство от Scopus (Elsevier). Това е версията за Laravel Go на PHP пакета [mgknetcom/scopus-laravel](https://github.com/mgknetcom/scopus-laravel) и следва устройството на пакетите на Spatie за Laravel Go.

Пакетът дава:

- авторски метрики (цитирания, документи, h-index, цитиращи документи, съавтори, предпочитано име, ORCID) чрез Author Retrieval API;
- пълно откриване на публикациите чрез търсене `AU-ID(...)` по страници;
- подробни данни по EID (Abstract Retrieval API) само за новите публикации;
- уеднаквени типове документи и преглед на предложенията за авторство;
- една двойка профил + EID само веднъж, разпознаване на вече съществуващи публикации чрез `Matcher` и безопасно повтаряне;
- задачи в опашка с общ лимит на заявките, уникалност и защита от застъпване;
- история на синхронизациите, чистене на стари данни и събития;
- клиент за Scopus, който не зависи от Laravel, и фалшив API за тестове.

Ключовете се четат само от средата. В пакета няма ключове.

## Инсталиране

```sh
go get github.com/mgknetcom/scopus-laravel-go
```

Добавете пакета в `bootstrap/app.go`:

```go
import scopus "github.com/mgknetcom/scopus-laravel-go"

Packages: []laravel.Package{
	scopus.New(),
},
```

`laravel migrate` създава `scopus_profiles`, `scopus_suggestions` и `scopus_sync_runs`. Ако приложението иска само да държи таблиците, задайте `cfg.Migrations = false` и копирайте `migrations/migrations.go`.

Настройките в `.env` на приложението (същите променливи като в PHP пакета):

```dotenv
SCOPUS_API_KEY=
SCOPUS_INSTITUTION_TOKEN=
SCOPUS_REQUESTS_PER_MINUTE=20
SCOPUS_QUEUE=default
SCOPUS_AUTO_IMPORT=false
SCOPUS_MAX_RETRY_AFTER=3600
SCOPUS_RETRY_FOR_MINUTES=360
SCOPUS_SYNC_RUNS_RETENTION_DAYS=90
SCOPUS_RESOLVED_RETENTION_DAYS=365
SCOPUS_RAW_PAYLOAD_RETENTION_DAYS=30
```

| Променлива | По подразбиране | Значение |
|---|---|---|
| `SCOPUS_API_KEY` | празно | Изпраща се като `X-ELS-APIKey`. Без нея приложението тръгва, а всяко извикване към Scopus връща `ErrMissingAPIKey`. |
| `SCOPUS_INSTITUTION_TOKEN` | празно | Изпраща се като `X-ELS-Insttoken`, когато е зададен. |
| `SCOPUS_AUTHOR_URL`, `SCOPUS_SEARCH_URL`, `SCOPUS_ABSTRACT_URL` | адресите на Elsevier | Трябва да са пълни http(s) адреси, иначе приложението не тръгва. |
| `SCOPUS_CONNECT_TIMEOUT`, `SCOPUS_TIMEOUT` | 5, 20 | Секунди. |
| `SCOPUS_USER_AGENT` | `mgknetcom-scopus-laravel-go/0.1` | |
| `SCOPUS_PAGE_SIZE`, `SCOPUS_MAX_RESULTS` | 200, 5000 | Размер на страница при търсене (най-много 200 в изгледа STANDARD) и горна граница за автор. |
| `SCOPUS_STORE_RAW_PAYLOADS` | false | Пази оригиналния JSON в `raw_payload`. |
| `SCOPUS_AUTO_IMPORT` | false | Импортира веднага всяка нова неразпозната публикация. Включете го само след като зададете `Importer`. |
| `SCOPUS_QUEUE_CONNECTION`, `SCOPUS_QUEUE` | по подразбиране, `default` | Къде отиват задачите. |
| `SCOPUS_REQUESTS_PER_MINUTE` | 20 | Общ лимит за всички работници чрез ограничителя на приложението. |
| `SCOPUS_MAX_RETRY_AFTER` | 3600 | Секунди, горна граница на изчакването след `429`. |
| `SCOPUS_RETRY_FOR_MINUTES` | 360 | Колко време задачата опитва отново. |
| `SCOPUS_*_RETENTION_DAYS` | 90, 365, 30 | Стойности по подразбиране на `scopus:prune`. |
| `SCOPUS_CACHE_LIFETIME_IN_MINUTES` | 0 (изключено) | Ново в Go: пази метриките и подробните данни в кеша на приложението. |
| `SCOPUS_CACHE_STORE` | основното хранилище | Хранилище на кеша за горното. |

Всяка настройка може да се смени в кода, след като средата е прочетена:

```go
scopus.New(func(cfg *scopus.Config) {
	cfg.Matcher = publications.ScopusMatcher{}
	cfg.Importer = publications.ScopusImporter{}
})
```

## Връзка с приложението

Пакетът държи данните от Scopus, но не предполага имената и схемата на моделите за потребители и публикации. Приложението дава два адаптера.

### Разпознаване на съществуващи публикации

`Matcher` проверява първо DOI, после точното уеднаквено заглавие. Върнатата препратка отбелязва публикацията като налична и спестява заявка за подробни данни и импортиране.

```go
cfg.Matcher = scopus.MatcherFunc(func(ctx context.Context, p scopus.Profile, w scopus.Work) (*scopus.Reference, error) {
	query := model.Query[models.Publication]()
	if w.DOI != "" {
		query = query.WhereEq("doi", w.DOI)
	} else {
		query = query.WhereRaw("lower(title) = ?", strings.ToLower(w.Title))
	}
	publication, err := query.First(ctx)
	if db.IsNotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &scopus.Reference{ModelType: "publications", ModelID: publication.ID, Reason: "DOI or exact title"}, nil
})
```

### Импортиране като предложение за авторство

`Importer` създава публикацията в приложението и я свързва със собственика на профила като чакащо авторство, за да го потвърди, преди да стане видима. Работи в транзакцията на импортирането: пишете с нейния `ctx`.

```go
cfg.Importer = scopus.ImporterFunc(func(ctx context.Context, s scopus.Suggestion) (scopus.Reference, error) {
	publication := models.Publication{Title: s.Title, Type: hostType(s.MappedType), Source: "scopus"}
	if err := model.Create(ctx, &publication); err != nil {
		return scopus.Reference{}, err
	}
	// Свържете собственика на профила като чакащ автор...
	return scopus.Reference{ModelType: "publications", ModelID: publication.ID, Reason: "Imported from Scopus"}, nil
})
```

Импортираната публикация трябва да остане извън публичните списъци, докато собственикът не приеме авторството. Това е работа на приложението.

## Употреба

```go
s := scopus.From(r) // контекст на заявка, задача или команда

profile, err := s.CreateProfile(r, "57212345678", "users", user.ID)
metrics, err := s.SyncProfile(r, profile.ID)   // записва метриките и синхронизацията
result, err := s.Discover(r, profile.ID)       // Found, Created, Updated, Matched
pending, err := s.Suggestions(r, profile.ID, scopus.SuggestionStatusPending)
ref, err := s.ImportSuggestion(r, pending[0].ID)
err = s.IgnoreSuggestion(r, id)                 // pending -> ignored
err = s.ReopenSuggestion(r, id)                 // ignored или failed -> pending
_, err = s.QueueProfileSync(r, profile.ID)      // в опашката вместо веднага
_, err = s.QueueDiscovery(r, profile.ID)
```

Правила при откриване (същите като в PHP пакета):

- публикация, разпозната от `Matcher`, се записва като `matched` без заявка за подробни данни; решение `imported` или `ignored` се запазва и се обновяват само данните;
- нова публикация получава подробните си данни и става `pending` (или се импортира веднага при `SCOPUS_AUTO_IMPORT`);
- нова публикация, чиито подробни данни никога няма да се получат (например HTTP 404), се записва като `failed`;
- позната публикация се обновява от резултата на търсенето, без да изтрива стойности, дошли само от подробните данни, и запазва статуса си;
- мястото в търсенето се записва след всяка страница, така че след временна грешка откриването продължава от последната завършена страница;
- дългите текстове се съкращават до ширината на колоната, за да не спре необичайно заглавие цялото откриване.

## Команди и график

```sh
laravel scopus:profiles:sync --stale=7 --limit=100
laravel scopus:profiles:sync 15
laravel scopus:works:discover --limit=100
laravel scopus:works:discover 15
laravel scopus:prune
laravel scopus:prune --runs=90 --resolved=365 --raw=30 --dry-run
```

Опциите се пишат преди номера на профила. Командите за синхронизация и откриване слагат по една уникална задача за профил в опашката. Графикът е в приложението:

```go
Schedule: func(ctx context.Context, s *schedule.Schedule) {
	s.Command("scopus:profiles:sync --stale=7 --limit=100").Daily()
	s.Command("scopus:works:discover --limit=100").Weekly()
	s.Command("scopus:prune").DailyAt("02:30")
},
```

Пуснете работник за опашката. Задачите делят един лимит (`SCOPUS_REQUESTS_PER_MINUTE`), уникални са за профил за един час и не се застъпват за един и същ профил. Отговор `429` връща задачата в опашката за времето от `Retry-After` (или от `X-RateLimit-Reset` на Elsevier), но не повече от `SCOPUS_MAX_RETRY_AFTER`. Задачите опитват отново до `SCOPUS_RETRY_FOR_MINUTES` вместо определен брой пъти и спират след три грешки. Грешки, които нов опит не оправя (отхвърлени ключове, липсващ запис, липсващ ключ), спират задачата веднага.

`scopus:prune` трие завършените синхронизации и предложенията `matched` или `failed` след срока им и чисти старите сурови данни. Предложенията `imported` и `ignored` не се трият никога: те пазят решение, а изтриването им би накарало следващото откриване да предложи публикацията отново.

## Събития

Слушайте с `laravel.Listen`:

- `ProfileSynced` след запис на метриките;
- `WorkDiscovered` след създаване, разпознаване, неуспех или обновяване на предложение (`Created` казва кое);
- `SuggestionImported` след като транзакцията на импортирането приключи;
- `SyncFailed` след неуспешна синхронизация или откриване (грешката е записана в профила и в синхронизацията).

## Клиентът за Scopus

`Client` не зависи от Laravel и работи във всяка Go програма:

```go
c, err := scopus.NewClient(scopus.ClientConfig{APIKey: os.Getenv("SCOPUS_API_KEY")})
metrics, err := c.AuthorMetrics(ctx, "57212345678")
for page, err := range c.WorkPages(ctx, "57212345678", 0) { /* page.Works, page.NextStart */ }
work, err := c.Abstract(ctx, page.Works[0])
```

Всяко извикване приема `context.Context`, `*http.Client` може да се подаде, а грешките работят с `errors.Is` и `errors.As`:

| Грешка | Кога |
|---|---|
| `ErrConfiguration` (`ErrMissingAPIKey`, `ErrInvalidAuthorID`, `ErrInvalidEID`, `ErrInvalidEndpoint`, `ErrInvalidOwner`, `ErrImporterNotConfigured`) | Преди каквато и да е заявка. |
| `*APIError` с `ErrUnauthorized` (401, 403), `ErrNotFound` (404), `ErrRateLimited` (429), `ErrQuotaExceeded` (429 с `X-ELS-Status: QUOTA_EXCEEDED`), `ErrServer` (5xx), `ErrInvalidResponse`, `ErrConnection` | Scopus не върна използваем отговор. В грешката има `Retryable`, `RetryAfter`, `HasRetryAfter` и `Quota` (от заглавките `X-RateLimit-*`). |

`IsRetryable(err)` и `RetryAfter(err)` са съкращения. Съобщенията за грешки никога не съдържат ключа, институционалния токен или мрежови подробности.

## Тестове на приложение

Заменете Scopus с фалшивия API в паметта:

```go
api := scopus.NewFakeAPI(0).
	SetMetrics("57212345678", scopus.AuthorMetrics{CitationCount: 120}).
	SetWorks("57212345678", scopus.Work{EID: "2-s2.0-1", Title: "A paper"}).
	Fail("abstract:2-s2.0-1", scopus.NewStatusError(429, time.Minute))

client := laraveltest.New(t, laravel.Options{
	Packages: []laravel.Package{scopus.New(func(cfg *scopus.Config) { cfg.API = api })},
})
```

`api.Calls()` връща направените извиквания. Задачите се тестват с `client.Attempt(scopus.SyncProfileJob{ProfileID: id})`, а слагането в опашка с `queuetest.New`.

## Съответствие с PHP пакета

| Laravel (PHP) | Laravel Go |
|---|---|
| `ScopusServiceProvider`, `config/scopus-laravel.php` | `scopus.New(...)`, `Config` от същите променливи `SCOPUS_*` |
| Връзки в контейнера за `PublicationMatcher`, `SuggestionImporter` | `Config.Matcher`, `Config.Importer` (`MatcherFunc`, `ImporterFunc`) |
| `ScopusApiClient`, `ScopusResponseMapper` | `Client` (без зависимост от Laravel) |
| `ScopusIntegration` | услугата `Scopus` (`scopus.From(ctx)`) |
| действието `ImportSuggestion` | `Scopus.ImportSuggestion` |
| модели Eloquent | структурите `Profile`, `Suggestion`, `SyncRun` с `TableName` |
| публикувана миграция | `migrations.All`, добавя се автоматично |
| задачите `SyncScopusProfile`, `DiscoverScopusWorks` | `SyncProfileJob`, `DiscoverWorksJob` |
| `RateLimited`, `WithoutOverlapping`, `ShouldBeUnique`, `retryUntil`, `maxExceptions` | `rate.Attempt`, заключване в кеша, `UniqueFor`, `RetryFor`, `MaxErrors` |
| команди на Artisan | същите имена на команди за `laravel` |
| събития на Laravel | същите имена, изпращани с `event.Dispatch` |
| `ScopusApiException`, `ScopusConfigurationException` | `*APIError` и грешките `ErrConfiguration` |
| `Http::fake()` в тестовете | `FakeAPI` или `httptest` с `Config.HTTPClient` |

## Какво не е пренесено

- **Администрацията във Filament** (ресурси за профили и предложения). В Laravel Go няма Filament. Всяко действие от нея (синхронизация, откриване, импортиране, игнориране, връщане за преглед) е метод на услугата, така че приложението може да направи свои екрани.
- **Проверката на собственика чрез morph map на Eloquent.** В Go няма morph map: `CreateProfile` проверява, че типът и номерът на собственика са зададени заедно, а дали собственикът съществува, проверява приложението. `ownerLabel()` също остава за приложението.
- **`vendor:publish` за настройки и миграции.** Настройките са в `Config`; за собствени таблици задайте `Migrations = false` и копирайте миграциите.

Ново в Go: кеш по желание за метриките и подробните данни, `Quota` от заглавките `X-RateLimit-*`, `ErrQuotaExceeded` и `FakeAPI`.

## Използване на API

Пакетът следва документираните от Elsevier Scopus Search, Abstract Retrieval и Author Retrieval API. Търсенето е с изгледа STANDARD (до 200 записа на страница) и изпраща `X-ELS-APIKey`, по желание `X-ELS-Insttoken` и уникален `X-ELS-ReqId` като заглавки.

- [Scopus Search API](https://dev.elsevier.com/documentation/SCOPUSSearchAPI.wadl)
- [Abstract Retrieval API](https://dev.elsevier.com/documentation/AbstractRetrievalAPI.wadl)
- [Лимити на Scopus API](https://dev.elsevier.com/api_key_settings.html)

Ако показва публично броя цитирания от Scopus, приложението отговаря за нужното указване на Scopus и връзките според условията на Elsevier.

## Разработка

Нужни са Go 1.27 и `go.laravel.com` v0.7.0. Всички проверки вървят в Docker, така че Go не е нужно да е инсталиран:

```sh
git config core.hooksPath .githooks   # веднъж за всяко копие: проверките преди всеки push
make check                            # gofmt, go mod tidy, vet, staticcheck, тестове с -race, govulncheck, без дълги тирета
make test
make fmt
```

Тестовете ползват сървъри `httptest`, данните в `testdata/` (от тестовете на PHP пакета) и SQLite в паметта. Никога не извикват истинския API на Elsevier. GitHub Actions пуска същите проверки само за pull request и за тагове на версии, а таг `v*.*.*` създава издание в GitHub от раздела му в CHANGELOG.

## Сигурност

Вижте [SECURITY.md](SECURITY.md). Съобщавайте за уязвимости поверително през GitHub.

## Лиценз

MIT. Вижте [LICENSE.md](LICENSE.md).
