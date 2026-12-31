# Reddit

The built-in `reddit` widget has been removed. If your config still contains `type: reddit`, Dynacat starts normally, logs a warning and does not show that widget. You can delete it from your config at any time.

## Why it was removed

Reddit has closed the ways a self-hosted dashboard could read posts:

| Access | What happened |
| ------ | ------------- |
| Signed-out `.json` endpoints | Blocked with `403` since May 2026 |
| API keys for `app-auth` | Self-service registration ended in November 2025 |
| RSS feeds, the widget's fallback | Discontinued in November 2026 |
| Public Data API | Due to shut down in March 2027 |

The widget relied on increasingly fragile workarounds that broke again and again, and with these changes it can no longer work reliably on its own.

## Alternative: Dynawidgets and rred

The replacement is a [Dynawidgets](configuration.md#dynawidgets) widget backed by [rred](https://github.com/rredtech/rred), a third-party app you host yourself. rred loads subreddit listing pages in a browser, caches the posts and images and serves them in the same format Reddit used.

> [!NOTE]
>
> rred is not part of Dynacat and is not affiliated with Reddit. You are responsible for how you use it, including compliance with Reddit's terms.

### 1. Install rred

You need Docker with Compose, or Podman. Run the setup script in an empty directory, it asks a few questions, writes the configuration and starts rred:

```sh
mkdir rred && cd rred
curl -fsSL https://raw.githubusercontent.com/rredtech/rred/main/setup.sh | bash
```

See the [rred documentation](https://github.com/rredtech/rred/tree/main/docs) to review the script first or to install it by hand.

### 2. Check that it works

rred listens on port `18765` by default:

```sh
curl http://localhost:18765/r/selfhosted.json
```

If this returns no posts, run `docker compose exec rred rred check`.

### 3. Add the widget

The [Reddit widget](https://github.com/Panonim/dynawidgets/tree/main/widgets/reddit) looks the same as the built-in one and uses most of its options:

```yaml
- type: dynawidgets
  widget: reddit
  title: r/selfhosted
  title-url: https://www.reddit.com/r/selfhosted/
  url: ${RRED_URL}
  cache: 30m
  update-interval: 25m
  options:
    subreddit: selfhosted
    show-thumbnails: true
```

Set the `RRED_URL` environment variable to the address of your rred instance without a trailing slash, such as `http://192.168.1.10:18765`. `localhost` does not work when Dynacat runs in Docker, because it refers to the Dynacat container itself.

`proxy`, `request-url-template` and `app-auth` are no longer available, because rred makes the requests to Reddit. See the widget's page for all options and how to pass a token if you set `api_token` in rred.

> [!WARNING]
>
> Do not expose rred to the internet without setting `api_token`.

### Troubleshooting

- **Timeout on the first load:** rred opens a browser to fetch a subreddit it has not cached yet, which can take longer than Dynacat waits. The widget retries by itself, or you can add the subreddit to rred's schedule with `docker compose exec rred rred subs add selfhosted`.
- **Image posts link to the wrong address:** set `RRED_PUBLIC_BASE_URL` in rred to an address your browser can reach.

## Using the RSS widget instead

rred also serves feeds, so the [RSS widget](configuration.md#rss) can show a subreddit without any template:

```yaml
- type: rss
  title: r/selfhosted
  feeds:
    - url: http://192.168.1.10:18765/r/selfhosted/.rss
```

## Limitations

rred only reads subreddit listings, so comment pages, user pages and the front page are not available. See the [rred documentation](https://github.com/rredtech/rred#reddit-compatible-endpoints) for the full list of endpoints and limits.
