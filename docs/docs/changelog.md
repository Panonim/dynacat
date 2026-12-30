# Changes for 3.0.5
- Added `history-duration` to the `monitor` widget to set how far back the `show-history` strip reaches, defaults to `1h`, the strip is no longer capped at 15 ticks
- Containers reporting `unhealthy` in the `docker-containers` and `docker-controller` widgets now show the warning icon instead of the OK icon
- Removed the `reddit` widget because Reddit closed the access it relied on, configs with `type: reddit` still load but log a warning and don't show the widget, see [Reddit](reddit.md) for the alternative
- Losing the live updates connection no longer reloads the page into a proxy error page, the dashboard stays visible with a "Live updates paused" banner and refreshes once the connection is back -> https://github.com/Panonim/dynacat/issues/233
- Live updates now send a keepalive so proxies like Cloudflare don't drop idle connections
- Plex episodes of the same series are now grouped into one card in the `latest-media` widget, linking to the series -> https://github.com/Panonim/dynacat/issues/234
- Fixed the `latest-media` widget briefly exposing Plex, Jellyfin and Emby image URLs containing the access token while it was updating
- Fixed logging out with `auto-redirect-oidc` skipping the OIDC provider after Dynacat restarted, which signed you straight back in -> https://github.com/Panonim/dynacat/issues/237
- A warning is now logged when logging out at the OIDC provider isn't possible
- Fixed deleted or reordered links in `bookmarks` groups coming back after saving in the UI editor -> https://github.com/Panonim/dynacat/issues/235
- Columns can now be moved left and right in the UI editor
- Fixed saving from the UI editor failing with indented included page files, and moving a widget up dropping another widget's include -> https://github.com/Panonim/dynacat/pull/252

# Changes for 3.0.4
- Images from private addresses work again without changing your widgets, as long as they come from a host the widget already requests (`custom-api`/`dynawidgets` `url` and `subrequests`, the `rss` feed URL) or a host written directly in the `template`, `html` source or `markdown` content. Images pointing anywhere else are still only fetched from public addresses
- Fixed image URLs containing `&` being fetched in their HTML-escaped form in `custom-api`, `html` and `markdown` widgets
- A server-side `to-do` list shared by several pages through the same `id` is now only reachable by users allowed on all of those pages
- Custom `search` autocomplete now checks that the user can access the widget's page
- The UI editor no longer sends the raw config of pages a `restrict-editing` user can view but not edit
- OIDC logins whose username matches a password user are now refused while password login is enabled
- Updated Go packages
- Added a duplicate button to widgets in the UI editor
- Widgets can now be moved to another page in the UI editor

# Changes for 3.0.3
- Added a `prowlarr` widget showing the health of your indexers, with `show: errors` to list only failing ones
- Calendar release preview popovers now color each release's title and type icon by its own state (`available`, `released`, `upcoming`) when `show-release-state` is enabled -> https://github.com/Panonim/dynacat/pull/206
- Calendar preview release coloring moved off `show-release-state` onto its own opt-in `release-state-color` toggle (`icon`, `title` or `both`) -> https://github.com/Panonim/dynacat/pull/206
- Fixed an issue where images in `latest-media` widget, were not responding to the device size
- Fixed a security issue where image URLs from feeds and other remote content could make Dynacat fetch internal addresses and expose them through the image cache
- Cached images are now checked to actually be images, so text, HTML or JSON is never stored even when the server labels it as one
- The `todo` database is no longer served from `/assets/`
- `docker-controller` actions now only work on containers and images the widget lists, and pulling is disabled with `show: containers`
- Dropped `javascript:` and other non-http links coming from Lobsters and Reddit RSS posts
- Updated Go to 1.26.10 and Go packages, Docker images now use Alpine 3.24
- Dynacat now shuts down cleanly on `SIGTERM`/`SIGINT` and exits with code `0` -> https://github.com/Panonim/dynacat/issues/210
- Fixed `calendar` widget disappearing when placed inside a `split-column` or `group` after a live update -> https://github.com/Panonim/dynacat/issues/209
- Added a `markdown` widget that renders markdown written inline or loaded from a file in `/assets`
- Added `HideCompactHeader` in server stats widget 
- `home-assistant` widget now rounds numeric states with more than two decimals -> https://github.com/Panonim/dynacat/pull/217
- Reddit widget's RSS fallback now backs off when Reddit rate limits it and keeps the last posts on screen instead of showing an error
- Fixed a security issue where the UI editor could be used to read Docker secrets and files, new `${secret:...}` and `${readFileFromEnv:...}` references written through the editor are now escaped, keep variables meant for widgets in your `.env` file
- `branding.custom-footer` is no longer shown on the login page
- Logging out now revokes the session token until Dynacat restarts, instead of only clearing the cookie
- The first run setup page now rejects requests coming from other websites
- Login attempts with unknown usernames now take as long as ones with known usernames
- `dynawidgets` templates are now only downloaded from the `Panonim/dynawidgets` repository, and automatic updates that change a template's `required` section are skipped until the cached template is deleted
- Dropped `javascript:`, `data:` and `vbscript:` links coming from `docker-containers` labels, the extension `Widget-Title-URL` header and search suggestions
- Loading a widget's content no longer forces it to refetch its data before its `cache` duration runs out
- The image cache is now cleaned up hourly, images unused for 30 days are removed and the cache is capped at 1 GiB, configurable with the `IMAGE_CACHE_MAX_IDLE`, `IMAGE_CACHE_CLEANUP_INTERVAL` and `IMAGE_CACHE_MAX_SIZE` environment variables
- RSS and Reddit responses are now size limited and Reddit requests time out

# Changes for 3.0.2
- Fixed a bug where users were randomly logged out after a config reload -> https://github.com/Panonim/dynacat/issues/174
- Fixed `secureImageURL` in `custom-api` never refreshing cached images, they are now re-downloaded after the widget `cache` duration -> https://github.com/Panonim/dynacat/issues/176
- Added support for passwordless Pi-hole v6 instances in `dns-stats` -> https://github.com/Panonim/dynacat/issues/177
- Added an opt-in `show-missing` option to `docker-containers` to display configured containers the engine no longer reports -> https://github.com/Panonim/dynacat/pull/173
- Added an opt-in `auto-redirect-oidc` auth option to skip the login page and go straight to the OIDC provider, requires `disable-password: true` -> https://github.com/Panonim/dynacat/issues/182
- Fixed Reddit widget returning `403` again by using Reddit's guest token on `oauth.reddit.com`, blocked requests now show a short error pointing to `app-auth`
- Reddit widget `search` now requires `app-auth` since Reddit no longer allows signed-out searches
- Reddit widget now falls back to the subreddit's RSS feed when Reddit blocks signed-out requests, points and comment counts are hidden for those posts
- Added a `home-assistant` widget showing entity states with toggles for lights, switches, fans and input booleans, using the same default icons as Home Assistant
- Added a `node-exporter` server type to `server-stats` so hosts running Prometheus node_exporter can be shown without the agent -> https://github.com/Panonim/dynacat/issues/172
- Added `page-background` and `global-background` page options to set a background image on one page or on every page
- Added a Windows installer
- Fixed a crash in the `monitor` widget when a site has no `url`, it now shows a site-specific error instead -> https://github.com/Panonim/dynacat/issues/192
- Fixed the database not being created properly on start, which broke the `todo` widget -> https://github.com/Panonim/dynacat/issues/196
- `mountpoints` and `mountpoint-order` now also apply to `remote` servers in `server-stats`
- Variables in commented out sections of the config and inline comments in env files are now ignored
- Widgets created by `widget editor` can now be split into seperate files 
- `compact` servers in `server-stats` now show the server name when the widget has more than one server
- Cross-page search in the `search` widget now includes pages restricted with `allowed-users` or `allowed-groups` for logged in users who can access them -> https://github.com/Panonim/dynacat/issues/198
- The UI editor is now only available to logged in users when authentication is configured, set `EDITOR_REQUIRE_LOGIN=false` to let anonymous visitors edit

# Changes for 3.0.1
- Updated docs website
- Fixed a bug where dashless includes would not work in the UI editor
- Fixed `releases` widget ignoring the `gitlab:`, `codeberg:` and `dockerhub:`
- Added a `mountpoint-order` option to server-stats -> https://github.com/Panonim/dynacat/issues/159
- Group widget refresh resets the active tab and causes subsequent clicks to open its title URL -> https://github.com/Panonim/dynacat/issues/157
- Fixed a bug where qBittorrent wasn't logging in correctly -> https://github.com/Panonim/dynacat/issues/155
- Fixed `clock` widget blanking after widget updates -> https://github.com/Panonim/dynacat/pull/160
- Calendar now shows releases on the previous and next month days visible in the grid -> https://github.com/Panonim/dynacat/issues/156
- Added a `grid` style to the `bookmarks` widget -> https://github.com/Panonim/dynacat/issues/162
- Allowed non-root users to use the folders easily -> https://github.com/Panonim/dynacat/issues/165
- Added .exe support for the releases
- Full text finding for bookmarks in `search` widget -> https://github.com/Panonim/dynacat/issues/167
- Added Small/Full column size controls to the page editor

# Changes for 3.0.0
- Moved the compose template to [Panonim/dynacat-compose-template](https://github.com/Panonim/dynacat-compose-template), the install command is now a single `curl | tar` with no `sed` renaming
- Added support for `tcp://`/`http://` remote Docker hosts to `sock-path` in the `docker-controller` widget, matching `docker-containers` -> https://github.com/Panonim/dynacat/issues/137
- Documented `id`/`parent` grouping for the `containers` property in `docker-containers` widget -> https://github.com/Panonim/dynacat/issues/134
- Fixed an issue where subrequests were not detected properly in `dynawidgets`
- Added automatic update checks for cached `dynawidgets` templates, with a notice on the widget when one changed
- Fixed `dynawidgets` protocol handling 
- Added an option to visually edit your configuration
- API, so you can now easily get all your data in external apps
- Fixed Navidrome in currently playing
- Added an option to see bookmarks, docker containers and monitors in search widget -> https://github.com/Panonim/dynacat/issues/126
- Fixed issues with releases performence in `calendar` widget 
- Made image fetching in `currently playing` more reliable
- Added a function in `calendar` widget when showing releases to also show release type
- Added a function in `calendar` widget to also show current state of the media e.g. grabbed
- Fixed issue with `search` widget highlighting
- Fixed Jellyfin issue where `playing` widget couldn't be resolved because of the api changes.
- Added a read-only JSON API for accessing widget data
- Added option to mark `monitor` as disabled
- Added `show-history` option to `monitor` widget showing a bar of the last hour of status checks
- Added a comparison to the previous run in `speedtest` widget
- Fixed a few security issues
- Fixed trash icon disappearing while dragging a `todo` item on mobile
- Fixed `todo` checkbox sitting too close to widget edge on mobile
- Fixed a lot of smaller ui issues (I lost count at some point tbh)
- Added [degoog](https://github.com/degoog-org/degoog) theme and engine 
- Fixed Reddit widget and Reddit RSS feeds returning `403` again after Reddit renamed the JS challenge token field -> https://github.com/Panonim/dynacat/issues/141
- Updated Go packages
- Updated docs to include missing blocky information
- Server stats not showing CPU temp and wrong platform name -> https://github.com/Panonim/dynacat/issues/135

# Changes for 2.4.0
- Added Brave Search as an autocompletion engine and normal one
- Added support for icons in the page title 
- Fixed issue where todo widget highlight was too short
- Fixed issue where in todo widget trash animation icon was slower than highlight
- Added speedtest widget
- Fixed issue where incorrect thumbnails were pulled for series
- Improved endpoint fetching by adding shared cache
- Fixed issue where testing repo wasnt properly detected in dynawidgets
- Fixed log level functionality -> https://github.com/Panonim/dynacat/pull/96
- Fixed incorrect daily percentage in market widget -> https://github.com/Panonim/dynacat/pull/117
- Added server-stats `compact: true` option -> https://github.com/Panonim/dynacat/pull/104
- Added support for Sonarr/Radarr releases in the `calendar` widget 
- Preserve auth redirect -> https://github.com/Panonim/dynacat/pull/120
- Fixed an issue where combining subreddits would show incorrect title
- Fixed an issue with theme syncing
- Fixed an issue with `latest-media` widgets interfering with each other -> https://github.com/Panonim/dynacat/issues/124
- Added setting to open stream instead of category if click on category -> https://github.com/Panonim/dynacat/pull/123

# Changes for 2.3.1
- Added support for loading environment variables from a file via `--env-file`
- Made initial loading faster by fetching data on service start
- Fixed an issue where `glance.yml` was not detected correctly which would cause issues when transitioning
- Fixed Reddit widget and Reddit RSS feeds returning `403` by mimicking a browser TLS handshake and solving the JS challenge for the `loid` cookie
- Bumped up Go packages to latest

# Changes for 2.3.0
- Removed photos from latest-media widget
- Fixed issue where latest-media widget wasn't receiving the correct thumbnail type from Plex
- Every widget now supports `frameless: true`
- Fixed issue with icons fallback when no svg is found 
- Added diffrent header support for monitor widget
- Fixed issue where `Currently Playing` widget grabbed incorrect cover for shows
- Fixed issue where qBittorrent would incorrectly detect current state when seeding 
- Fixed issue where page doesnt load correctly on browser reload
- Fixed issue where key-binding only works when there are search widgets
- Fixed issue where server-stats disk usage were shown incorrectly -> https://github.com/Panonim/dynacat/issues/89
- Fixed issue where grouped tabs would reset after refresh -> https://github.com/Panonim/dynacat/issues/93
- Added ability to have navbar hidden on desktop, show it on hover (hover height area 22px) -> https://github.com/Panonim/dynacat/pull/91
- Added ability to center nav-item elements on navbar on desktop -> https://github.com/Panonim/dynacat/pull/91
- Added ability to hide logo from navbar -> https://github.com/Panonim/dynacat/pull/91
- Fixed rendering user svg from branding correctly -> https://github.com/Panonim/dynacat/pull/91
- Fixed issue where failed pulls from Youtube would block other fetches -> https://github.com/Panonim/dynacat/issues/94
- Made Github fetches faster -> https://github.com/Panonim/dynacat/pull/97
- Fixed issue with incorrect PKCE handling in OIDC
- Made RSS feed render faster -> https://github.com/Panonim/dynacat/pull/99
- Made key-bindings work with other keyboard layouts -> https://github.com/Panonim/dynacat/pull/99

# Changes for 2.2.3
- Add utility functions for array manipulation -> https://github.com/Panonim/dynacat/pull/60
- Key Binding for easier navigation between pages
- Fixed search widget query for bangs
- Added start on page open for stopwatch widget
- Fixed issue where groups would open multiple of the same links
- Added caching for every widget 
- Fixed issues with `markets` pulling
- Allowed to invert colors in `markets` widget

# Changes for 2.2.2
- Resolved an issue where Reddit denied requests

# Changes for 2.2.1
- Fixed `videos` widget collapsing state
- Updated OIDC documentation
- Cross iFrame embeding fix

# Changes for 2.2.0
- OICD Support
- Dynamic Updates Documentation
- Add Navidrome to the "playing" widget
- Added `dynawidgets` 
- Stopwatch widget
- Security Updates
- Allow insecure for `changedetection` widget 
- Added icon support for titles
- Added icon support for bangs in search widget
- Added search completion using ddg api
- Allowed to press `enter` to login 
- Add cursor pointer to youtube thumbnails
- Added `{{hide}}` function to cutom-api widget
