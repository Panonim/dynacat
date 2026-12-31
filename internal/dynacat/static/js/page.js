import { setupPopovers } from './popover.js';
import { setupMasonries } from './masonry.js';
import { throttledDebounce, isElementVisible, openURLInNewTab, isNavigableURL } from './utils.js';
import { elem, find, findAll } from './templating.js';

async function fetchPageContent(pageData) {
    // TODO: handle non 200 status codes/time outs
    // TODO: add retries
    const response = await fetch(`${pageData.baseURL}/api/pages/${pageData.slug}/content/`);
    const content = await response.text();

    return {
        content,
        isCacheBuilding: response.headers.get("X-Dynacat-Cache-Building") === "true",
    };
}

let carouselResizeListenerInitialized = false;

function setupCarousels() {
    const carouselElements = document.getElementsByClassName("carousel-container");

    if (carouselElements.length == 0) {
        return;
    }

    if (!carouselResizeListenerInitialized) {
        carouselResizeListenerInitialized = true;

        const determineAllSideCutoffs = throttledDebounce(() => {
            const carousels = document.getElementsByClassName("carousel-container");

            for (let i = 0; i < carousels.length; i++) {
                if (carousels[i]._determineSideCutoffs) carousels[i]._determineSideCutoffs();
            }
        }, 20, 100);

        window.addEventListener("resize", determineAllSideCutoffs);
    }

    for (let i = 0; i < carouselElements.length; i++) {
        const carousel = carouselElements[i];

        if (carousel.dataset.initialized) continue;
        carousel.dataset.initialized = "true";

        carousel.classList.add("show-right-cutoff");
        const itemsContainer = carousel.getElementsByClassName("carousel-items-container")[0];

        const determineSideCutoffs = () => {
            if (itemsContainer.scrollLeft != 0) {
                carousel.classList.add("show-left-cutoff");
            } else {
                carousel.classList.remove("show-left-cutoff");
            }

            if (Math.ceil(itemsContainer.scrollLeft) + itemsContainer.clientWidth < itemsContainer.scrollWidth) {
                carousel.classList.add("show-right-cutoff");
            } else {
                carousel.classList.remove("show-right-cutoff");
            }
        }

        const determineSideCutoffsRateLimited = throttledDebounce(determineSideCutoffs, 20, 100);

        // A morph reuses the container while wiping data-initialized, so drop the previous handler.
        if (itemsContainer._carouselScrollHandler) {
            itemsContainer.removeEventListener("scroll", itemsContainer._carouselScrollHandler);
        }

        itemsContainer._carouselScrollHandler = determineSideCutoffsRateLimited;
        itemsContainer.addEventListener("scroll", determineSideCutoffsRateLimited);
        carousel._determineSideCutoffs = determineSideCutoffs;

        if (pageSetupComplete) {
            determineSideCutoffs();
        } else {
            afterContentReady(determineSideCutoffs);
        }
    }
}

const minuteInSeconds = 60;
const hourInSeconds = minuteInSeconds * 60;
const dayInSeconds = hourInSeconds * 24;
const monthInSeconds = dayInSeconds * 30.4;
const yearInSeconds = dayInSeconds * 365;

function timestampToRelativeTime(timestamp) {
    let delta = Math.round((Date.now() / 1000) - timestamp);
    let prefix = "";

    if (delta < 0) {
        delta = -delta;
        prefix = "in ";
    }

    if (delta < minuteInSeconds) {
        return prefix + "1m";
    }
    if (delta < hourInSeconds) {
        return prefix + Math.floor(delta / minuteInSeconds) + "m";
    }
    if (delta < dayInSeconds) {
        return prefix + Math.floor(delta / hourInSeconds) + "h";
    }
    if (delta < monthInSeconds) {
        return prefix + Math.floor(delta / dayInSeconds) + "d";
    }
    if (delta < yearInSeconds) {
        return prefix + Math.floor(delta / monthInSeconds) + "mo";
    }

    return prefix + Math.floor(delta / yearInSeconds) + "y";
}

function updateRelativeTimeForElements(elements)
{
    for (let i = 0; i < elements.length; i++)
    {
        const element = elements[i];
        const timestamp = element.dataset.dynamicRelativeTime;

        if (timestamp === undefined)
            continue

        element.textContent = timestampToRelativeTime(timestamp);
    }
}

let keybindState = { pressedKeys: [], chordTimeout: null };

function normalizedEventKey(event) {
    const key = event.key.toLowerCase();
    if (/^[a-z0-9]$/.test(key)) return key;
    if (/^Key[A-Z]$/.test(event.code)) return event.code.slice(3).toLowerCase();
    if (/^Digit[0-9]$/.test(event.code)) return event.code.slice(5);
    return "";
}

function setupKeybinds() {
    const nav = document.querySelector("nav.nav");
    if (!nav) return;

    const CHORD_TIMEOUT_MS = 1500;

    function getLinks() {
        return Array.from(nav.querySelectorAll("a[data-key-bind]"));
    }

    function normalizedBind(link) {
        return link.dataset.keyBind.trim().toLowerCase();
    }

    function resetKeybindState() {
        keybindState.pressedKeys = [];
        getLinks().forEach(link => {
            const hint = link.querySelector(".nav-keybind-hint");
            if (hint) hint.classList.remove("is-active");
        });
    }

    function activateMatchingHints(prefix) {
        const p = prefix.join(" ");
        getLinks().forEach(link => {
            const bind = normalizedBind(link);
            const hint = link.querySelector(".nav-keybind-hint");
            if (!hint) return;
            const isMatching = bind.startsWith(p);
            hint.classList.toggle("is-active", isMatching);
            if (isMatching && bind.includes(" ")) {
                const parts = bind.split(" ");
                hint.textContent = parts.slice(1).join(" ");
            }
        });
    }

    document.addEventListener("keydown", (event) => {
        const tag = document.activeElement.tagName;
        if (['INPUT', 'TEXTAREA', 'SELECT'].includes(tag)) return;
        if (document.activeElement.isContentEditable) return;
        if (event.ctrlKey || event.metaKey || event.altKey) return;

        const key = normalizedEventKey(event);
        if (!key) return;

        clearTimeout(keybindState.chordTimeout);

        const candidate = [...keybindState.pressedKeys, key];
        const candidateStr = candidate.join(" ");

        const links = getLinks();
        const exactMatch = links.find(l => normalizedBind(l) === candidateStr);
        const partialMatch = links.some(l => normalizedBind(l).startsWith(candidateStr + " "));

        if (exactMatch) {
            event.preventDefault();
            resetKeybindState();
            window.location.href = exactMatch.href;
            return;
        }

        if (partialMatch) {
            event.preventDefault();
            keybindState.pressedKeys = candidate;
            activateMatchingHints(keybindState.pressedKeys);
            keybindState.chordTimeout = setTimeout(resetKeybindState, CHORD_TIMEOUT_MS);
            return;
        }

        resetKeybindState();
    }, true);
}

function setupSearchBoxes() {
    const searchWidgets = document.getElementsByClassName("search");

    if (searchWidgets.length == 0) {
        return;
    }

    for (let i = 0; i < searchWidgets.length; i++) {
        const widget = searchWidgets[i];
        const defaultSearchUrl = widget.dataset.defaultSearchUrl;
        const target = widget.dataset.target || "_blank";
        const newTab = widget.dataset.newTab === "true";
        const formElement = widget.getElementsByClassName("search-form")[0];
        const inputElement = widget.getElementsByClassName("search-input")[0];
        const bangElement = widget.getElementsByClassName("search-bang")[0];
        const bangIconElement = widget.querySelector(".search-bang-icon");
        const searchIconElement = widget.querySelector(".search-icon");
        const bangs = widget.querySelectorAll(".search-bangs > input");
        const bangsMap = {};
        const kbdElement = widget.getElementsByTagName("kbd")[0];
        let currentBang = null;
        let lastQuery = "";

        for (let j = 0; j < bangs.length; j++) {
            const bang = bangs[j];
            bangsMap[bang.dataset.shortcut] = bang;
        }

        const submitSearch = (openInNewTab) => {
            const input = inputElement.value.trim();
            let query;
            let searchUrlTemplate;

            if (currentBang != null) {
                const shortcut = currentBang.dataset.shortcut;
                const rawQuery = input.startsWith(shortcut) ? input.slice(shortcut.length) : input;
                query = rawQuery.trim();
                searchUrlTemplate = currentBang.dataset.url;
            } else {
                query = input;
                searchUrlTemplate = defaultSearchUrl;
            }
            if (query.length == 0 && currentBang == null) {
                return;
            }

            const encodedQuery = encodeURIComponent(query);
            const url = searchUrlTemplate
                .replace("!QUERY!", encodedQuery)
                .replace("{QUERY}", encodedQuery);

            if (openInNewTab) {
                window.open(url, target).focus();
            } else {
                window.location.href = url;
            }

            lastQuery = query;
            inputElement.value = "";
        };

        const handleKeyDown = (event) => {
            if (event.key == "Escape") {
                inputElement.blur();
                return;
            }

            if (event.key == "Enter") {
                event.preventDefault();
                const openInNewTab = newTab && !event.ctrlKey || !newTab && event.ctrlKey;
                submitSearch(openInNewTab);
                return;
            }

            if (event.key == "ArrowUp" && lastQuery.length > 0) {
                inputElement.value = lastQuery;
                return;
            }
        };

        formElement.addEventListener("submit", (event) => {
            event.preventDefault();
            submitSearch(newTab);
        });

        const changeCurrentBang = (bang) => {
            currentBang = bang;
            bangElement.textContent = bang != null ? bang.dataset.title : "";
            if (bangIconElement) {
                if (bang != null && bang.dataset.icon) {
                    bangIconElement.src = bang.dataset.icon;
                    bangIconElement.classList.toggle("flat-icon", bang.dataset.iconAutoInvert === "true");
                    bangIconElement.classList.add("active");
                    if (searchIconElement) searchIconElement.style.display = "none";
                } else {
                    bangIconElement.classList.remove("active");
                    bangIconElement.src = "";
                    if (searchIconElement) searchIconElement.style.display = "";
                }
            }
        }

        const handleInput = (event) => {
            const value = event.target.value.trim();
            if (value in bangsMap) {
                changeCurrentBang(bangsMap[value]);
                return;
            }

            const words = value.split(" ");
            if (words.length >= 2 && words[0] in bangsMap) {
                changeCurrentBang(bangsMap[words[0]]);
                return;
            }

            changeCurrentBang(null);
        };

        inputElement.addEventListener("focus", () => {
            document.addEventListener("keydown", handleKeyDown);
            document.addEventListener("input", handleInput);
        });
        inputElement.addEventListener("blur", () => {
            document.removeEventListener("keydown", handleKeyDown);
            document.removeEventListener("input", handleInput);
        });

        document.addEventListener("keydown", (event) => {
            if (['INPUT', 'TEXTAREA'].includes(document.activeElement.tagName)) return;
            if (event.code != "KeyS") return;
            if (keybindState.pressedKeys.length > 0) return;

            inputElement.focus();
            event.preventDefault();
        });

        kbdElement.addEventListener("mousedown", () => {
            requestAnimationFrame(() => inputElement.focus());
        });

        if (inputElement.hasAttribute("autofocus")) {
            requestAnimationFrame(() => {
                inputElement.focus();
            });
        }

        if (widget.dataset.autocomplete === "true" || widget.dataset.targetsEnabled === "true") {
            const autocompleteEnabled = widget.dataset.autocomplete === "true";
            const targetsEnabled = widget.dataset.targetsEnabled === "true";
            const autocompleteEl = widget.querySelector(".search-autocomplete");
            const toWords = (text) => text.toLowerCase().split(/[^\p{L}\p{N}]+/u).filter(Boolean);
            const targets = Array.from(widget.querySelectorAll(".search-targets > input")).map((el) => ({
                type: "target",
                kind: el.dataset.kind || "bookmark",
                title: el.dataset.title,
                titleWords: toWords(el.dataset.title || ""),
                url: el.dataset.url,
                target: el.dataset.target || "",
                icon: el.dataset.icon || "",
                iconAutoInvert: el.dataset.iconAutoInvert === "true",
            }));
            if (widget.dataset.restrictedTargetsWidgetId) {
                const targetKey = (t) => t.kind + "\0" + t.title + "\0" + t.url;
                fetch(pageData.baseURL + "/api/search/" + encodeURIComponent(widget.dataset.restrictedTargetsWidgetId) + "/targets")
                    .then((r) => r.ok ? r.json() : [])
                    .then((data) => {
                        const known = new Set(targets.map(targetKey));
                        for (const t of data) {
                            if (known.has(targetKey(t))) continue;
                            targets.push({ type: "target", ...t, titleWords: toWords(t.title || "") });
                        }
                        const query = inputElement.value.trim();
                        if (query && query === acQuery) {
                            renderAC([...matchTargets(query), ...acItems.filter((item) => item.type === "phrase")]);
                        }
                    })
                    .catch(() => {});
            }
            let acItems = [];
            let acQuery = "";
            let acIndex = -1;
            let acDebounce = null;
            let acVisible = false;
            let acRepositioner = null;
            let acRepositionFrame = null;

            const repositionAC = () => {
                const rect = widget.getBoundingClientRect();
                const viewportH = window.innerHeight;
                const spaceBelow = viewportH - rect.bottom;
                const spaceAbove = rect.top;
                const maxH = 280;

                const goAbove = spaceBelow < 120 && spaceAbove > spaceBelow;

                autocompleteEl.style.left = rect.left + "px";
                autocompleteEl.style.width = rect.width + "px";

                if (goAbove) {
                    autocompleteEl.style.top = "";
                    autocompleteEl.style.bottom = (viewportH - rect.top) + "px";
                    autocompleteEl.style.maxHeight = Math.min(maxH, spaceAbove - 4) + "px";
                } else {
                    autocompleteEl.style.top = rect.bottom + "px";
                    autocompleteEl.style.bottom = "";
                    autocompleteEl.style.maxHeight = Math.min(maxH, spaceBelow - 4) + "px";
                }

                autocompleteEl.classList.toggle("search-autocomplete-above", goAbove);
                widget.classList.toggle("search-suggestions-above", goAbove);
                widget.classList.toggle("search-suggestions-below", !goAbove);
            };

            const throttledRepositionAC = () => {
                if (acRepositionFrame) return;
                acRepositionFrame = requestAnimationFrame(() => {
                    repositionAC();
                    acRepositionFrame = null;
                });
            };

            const showAC = () => {
                repositionAC();
                if (!acRepositioner) {
                    acRepositioner = throttledRepositionAC;
                    window.addEventListener("scroll", throttledRepositionAC, { passive: true });
                    window.addEventListener("resize", throttledRepositionAC, { passive: true });
                }
                autocompleteEl.classList.add("active");
                acVisible = true;
            };

            const hideAC = () => {
                if (acRepositioner) {
                    window.removeEventListener("scroll", acRepositioner);
                    window.removeEventListener("resize", acRepositioner);
                    acRepositioner = null;
                }
                if (acRepositionFrame) {
                    cancelAnimationFrame(acRepositionFrame);
                    acRepositionFrame = null;
                }
                autocompleteEl.classList.remove("active", "search-autocomplete-above");
                widget.classList.remove("search-suggestions-above", "search-suggestions-below");
                acVisible = false;
                acIndex = -1;
            };

            const setACIndex = (i) => {
                const items = autocompleteEl.querySelectorAll(".search-autocomplete-item");
                items.forEach((el, j) => el.classList.toggle("selected", j === i));
                acIndex = i;
            };

            const TARGET_MATCH_LIMIT = 3;
            const TARGET_FALLBACK_GLYPHS = { bookmark: "↗", docker: "▣", monitor: "◉" };

            // Every query word must prefix some title word and each kind gets its own limit so bookmarks can't crowd out containers or sites.
            const matchTargets = (query) => {
                if (!targetsEnabled || !query) return [];
                const queryWords = toWords(query);
                if (queryWords.length === 0) return [];
                const countPerKind = {};

                return targets.filter((t) => {
                    if (!queryWords.every((q) => t.titleWords.some((w) => w.startsWith(q)))) return false;
                    countPerKind[t.kind] = (countPerKind[t.kind] || 0) + 1;
                    return countPerKind[t.kind] <= TARGET_MATCH_LIMIT;
                });
            };

            const selectItem = (item) => {
                if (item.type === "target") {
                    hideAC();
                    if (!isNavigableURL(item.url)) return;
                    if (item.target === "_blank") {
                        window.open(item.url, item.target).focus();
                    } else {
                        window.location.href = item.url;
                    }
                    return;
                }

                inputElement.value = item.phrase;
                hideAC();
                submitSearch(newTab);
            };

            const renderAC = (items) => {
                acItems = items;
                acIndex = -1;
                autocompleteEl.innerHTML = "";
                if (items.length === 0) { hideAC(); return; }
                items.forEach((acItem, idx) => {
                    const item = document.createElement("div");

                    if (acItem.type === "target") {
                        item.className = "search-autocomplete-item search-autocomplete-item-target search-autocomplete-item-" + acItem.kind;
                        if (acItem.icon) {
                            const icon = document.createElement("img");
                            icon.className = "search-autocomplete-item-target-icon" + (acItem.iconAutoInvert ? " flat-icon" : "");
                            icon.src = acItem.icon;
                            icon.alt = "";
                            item.appendChild(icon);
                        } else {
                            const fallback = document.createElement("span");
                            fallback.className = "search-autocomplete-item-target-fallback";
                            fallback.textContent = TARGET_FALLBACK_GLYPHS[acItem.kind] || TARGET_FALLBACK_GLYPHS.bookmark;
                            item.appendChild(fallback);
                        }
                        const label = document.createElement("span");
                        label.textContent = acItem.title;
                        item.appendChild(label);
                    } else {
                        item.className = "search-autocomplete-item";
                        item.textContent = acItem.phrase;
                    }

                    item.addEventListener("mousedown", (e) => {
                        e.preventDefault();
                        selectItem(acItem);
                    });
                    item.addEventListener("mousemove", () => {
                        setACIndex(idx);
                    });
                    autocompleteEl.appendChild(item);
                });
                showAC();
            };

            const updateSuggestions = (query, phraseItems) => {
                if (inputElement.value.trim() !== query) return;
                acQuery = query;
                renderAC([...matchTargets(query), ...phraseItems]);
            };

            const fetchSuggestions = (query) => {
                if (!query || currentBang != null) {
                    hideAC();
                    return;
                }

                if (!autocompleteEnabled || query.length < 2) {
                    updateSuggestions(query, []);
                    return;
                }

                const provider = widget.dataset.autocompleteProvider || "duckduckgo";
                let suggestionsUrl = pageData.baseURL + "/api/search/autocomplete?q=" + encodeURIComponent(query) + "&provider=" + encodeURIComponent(provider);
                if (provider === "custom" && widget.dataset.autocompleteWidgetId) {
                    suggestionsUrl += "&widgetId=" + encodeURIComponent(widget.dataset.autocompleteWidgetId);
                }
                fetch(suggestionsUrl)
                    .then((r) => r.json())
                    .then((data) => {
                        updateSuggestions(query, data.map((d) => ({ type: "phrase", phrase: d.phrase })));
                    })
                    .catch(() => updateSuggestions(query, []));
            };

            inputElement.addEventListener("input", () => {
                const value = inputElement.value.trim();
                clearTimeout(acDebounce);
                if (!value || currentBang != null) { hideAC(); return; }
                acDebounce = setTimeout(() => fetchSuggestions(value), 220);
            });

            inputElement.addEventListener("keydown", (event) => {
                if (!acVisible) return;
                if (event.key === "ArrowDown") {
                    event.preventDefault();
                    setACIndex(Math.min(acIndex + 1, acItems.length - 1));
                } else if (event.key === "ArrowUp") {
                    // Stop the document handler from also restoring the last query.
                    event.preventDefault();
                    event.stopPropagation();
                    setACIndex(Math.max(acIndex - 1, -1));
                } else if (event.key === "Enter" && acIndex >= 0) {
                    // Stop the document handler from also running a search for the query.
                    event.preventDefault();
                    event.stopPropagation();
                    selectItem(acItems[acIndex]);
                } else if (event.key === "Escape") {
                    hideAC();
                }
            });

            inputElement.addEventListener("blur", () => {
                setTimeout(() => {
                    if (document.activeElement !== inputElement) {
                        hideAC();
                    }
                }, 200);
            });
        }
    }
}

function setupDynamicRelativeTime() {
    updateRelativeTimeForElements(document.querySelectorAll("[data-dynamic-relative-time]"));

    if (dynamicRelativeTimeInitialized) return;
    dynamicRelativeTimeInitialized = true;

    const updateInterval = 60 * 1000;
    let lastUpdateTime = Date.now();

    const updateElementsAndTimestamp = () => {
        updateRelativeTimeForElements(document.querySelectorAll("[data-dynamic-relative-time]"));
        lastUpdateTime = Date.now();
    };

    const scheduleRepeatingUpdate = () => setInterval(updateElementsAndTimestamp, updateInterval);

    if (document.hidden === undefined) {
        scheduleRepeatingUpdate();
        return;
    }

    let timeout = scheduleRepeatingUpdate();

    document.addEventListener("visibilitychange", () => {
        if (document.hidden) {
            clearTimeout(timeout);
            return;
        }

        const delta = Date.now() - lastUpdateTime;

        if (delta >= updateInterval) {
            updateElementsAndTimestamp();
            timeout = scheduleRepeatingUpdate();
            return;
        }

        timeout = setTimeout(() => {
            updateElementsAndTimestamp();
            timeout = scheduleRepeatingUpdate();
        }, updateInterval - delta);
    });
}

const _groupTabSetters = new WeakMap();

function setupGroups() {
    const groups = document.getElementsByClassName("widget-type-group");

    if (groups.length == 0) {
        return;
    }

    for (let g = 0; g < groups.length; g++) {
        const group = groups[g];

        const headerEl = group.getElementsByClassName("widget-header")[0];
        if (!headerEl) continue;

        const titles = headerEl.children;
        let current = parseInt(group.dataset.currentTab ?? "0", 10);

        if (Number.isNaN(current) || current < 0 || current >= titles.length) {
            current = 0;
        }

        if (_groupTabSetters.has(headerEl)) {
            _groupTabSetters.get(headerEl)(current);
            continue;
        }

        const tabs = group.getElementsByClassName("widget-group-contents")[0].children;

        const setCurrentTab = (nextCurrent) => {
            current = nextCurrent;
            group.dataset.currentTab = String(nextCurrent);

            for (let i = 0; i < titles.length; i++) {
                titles[i].classList.remove("widget-group-title-current");
                titles[i].setAttribute("aria-selected", "false");
                tabs[i].classList.remove("widget-group-content-current");
                tabs[i].setAttribute("aria-hidden", "true");
            }

            const title = titles[nextCurrent];
            const tab = tabs[nextCurrent];

            if (!title || !tab) {
                return;
            }

            title.classList.add("widget-group-title-current");
            title.setAttribute("aria-selected", "true");
            tab.classList.add("widget-group-content-current");
            tab.style.animation = '';
            tab.setAttribute("aria-hidden", "false");
        };

        for (let t = 0; t < titles.length; t++) {
            const title = titles[t];

            if (title.dataset.titleUrl !== undefined) {
                title.addEventListener("mousedown", (event) => {
                    if (event.button != 1) {
                        return;
                    }

                    openURLInNewTab(title.dataset.titleUrl, false);
                    event.preventDefault();
                });
            }

            title.addEventListener("click", () => {
                if (t == current) {
                    if (title.dataset.titleUrl !== undefined) {
                        openURLInNewTab(title.dataset.titleUrl);
                    }

                    return;
                }

                for (let i = 0; i < titles.length; i++) {
                    titles[i].classList.remove("widget-group-title-current");
                    titles[i].setAttribute("aria-selected", "false");
                    tabs[i].classList.remove("widget-group-content-current");
                    tabs[i].setAttribute("aria-hidden", "true");
                }

                if (current < t) {
                    tabs[t].dataset.direction = "right";
                } else {
                    tabs[t].dataset.direction = "left";
                }

                setCurrentTab(t);
            });
        }

        _groupTabSetters.set(headerEl, setCurrentTab);
        setCurrentTab(current);
    }
}

function setupImageFallbacks() {
    document.querySelectorAll("img[data-fallback-src]:not([loading=lazy])").forEach(img => {
        if (img._fallbackHandler) {
            img.removeEventListener("error", img._fallbackHandler);
        }

        const handler = function() {
            img.removeEventListener("error", handler);
            const fallback = img.dataset.fallbackSrc;
            if (fallback && img.src !== fallback) {
                img.src = fallback;
            }
        };

        img._fallbackHandler = handler;
        img.addEventListener("error", handler);
    });
}

function setupLazyImages() {
    const images = document.querySelectorAll("img[loading=lazy]");

    if (images.length == 0) {
        return;
    }

    function imageFinishedTransition(image) {
        image.classList.add("finished-transition");
    }

    const processImages = () => {
        setTimeout(() => {
            for (let i = 0; i < images.length; i++) {
                const image = images[i];

                if (image.dataset.lazyInitialized) continue;
                image.dataset.lazyInitialized = "true";

                const handleLoad = () => {
                    image.classList.add("loaded");
                    setTimeout(() => imageFinishedTransition(image), 400);
                };

                const handleError = () => {
                    const fallbackSrc = image.dataset.fallbackSrc;
                    if (fallbackSrc && image.src !== fallbackSrc) {
                        image.src = fallbackSrc;
                        return;
                    }

                    image.style.display = "none";
                };

                if (image.complete) {
                    if (image.naturalHeight > 0) {
                        image.classList.add("cached");
                        setTimeout(() => imageFinishedTransition(image), 1);
                    } else {
                        handleError();
                    }
                } else {
                    image.addEventListener("load", handleLoad);
                    image.addEventListener("error", handleError);
                }
            }
        }, 1);
    };

    if (pageSetupComplete) {
        processImages();
    } else {
        afterContentReady(processImages);
    }
}

function getCollapsibleContainerStates(element) {
    const allContainers = [...element.querySelectorAll('.collapsible-container')];
    return allContainers.map((container) => container.classList.contains('container-expanded'));
}

function restoreCollapsibleContainerStates(element, containerStates) {
    if (!containerStates.length) return;

    const allContainers = [...element.querySelectorAll('.collapsible-container')];

    for (let index = 0; index < containerStates.length; index++) {
        const container = allContainers[index];
        if (!container) continue;

        const button = container.nextElementSibling;
        if (button && button.classList.contains('expand-toggle-button')) {
            const shouldBeExpanded = containerStates[index];
            const isExpanded = container.classList.contains('container-expanded');

            if (isExpanded === shouldBeExpanded) {
                continue;
            }

            container.classList.add('no-reveal-animation');
            if (typeof button.setExpandedState === 'function') {
                button.setExpandedState(shouldBeExpanded, { skipScrollAdjustment: true });
            } else {
                button.click();
            }
        }
    }
}

function getGroupTabStates(element) {
    const groups = [...element.querySelectorAll('.widget-type-group')];
    return groups.map((group) => {
        const currentTab = parseInt(group.dataset.currentTab ?? "0", 10);
        return Number.isNaN(currentTab) ? 0 : currentTab;
    });
}

function restoreGroupTabStates(element, groupTabStates) {
    if (!groupTabStates.length) return;

    const groups = [...element.querySelectorAll('.widget-type-group')];

    for (let index = 0; index < groupTabStates.length; index++) {
        const group = groups[index];
        if (!group) continue;

        group.dataset.currentTab = String(groupTabStates[index]);
    }
}

function attachExpandToggleButton(collapsibleContainer) {
    const showMoreText = "Show more";
    const showLessText = "Show less";

    let expanded = collapsibleContainer.classList.contains("container-expanded");
    const button = document.createElement("button");
    const icon = document.createElement("span");
    icon.classList.add("expand-toggle-button-icon");
    const textNode = document.createTextNode(showMoreText);
    button.classList.add("expand-toggle-button");
    const setExpandedState = (nextExpanded, options = {}) => {
        const skipScrollAdjustment = options.skipScrollAdjustment === true;
        expanded = nextExpanded;

        if (expanded) {
            collapsibleContainer.classList.add("container-expanded");
            button.classList.add("container-expanded");
            textNode.nodeValue = showLessText;
            return;
        }

        const topBefore = skipScrollAdjustment ? 0 : button.getClientRects()[0].top;

        collapsibleContainer.classList.remove("no-reveal-animation");
        collapsibleContainer.classList.remove("container-expanded");
        button.classList.remove("container-expanded");
        textNode.nodeValue = showMoreText;

        if (skipScrollAdjustment) {
            return;
        }

        const topAfter = button.getClientRects()[0].top;

        if (topAfter > 0)
            return;

        window.scrollBy({
            top: topAfter - topBefore,
            behavior: "instant"
        });
    };
    button.append(textNode, icon);
    button.setExpandedState = setExpandedState;
    setExpandedState(expanded, { skipScrollAdjustment: true });
    button.addEventListener("click", () => setExpandedState(!expanded));

    collapsibleContainer.after(button);

    return button;
};


function setupCollapsibleLists() {
    const collapsibleLists = document.querySelectorAll(".list.collapsible-container");

    if (collapsibleLists.length == 0) {
        return;
    }

    for (let i = 0; i < collapsibleLists.length; i++) {
        const list = collapsibleLists[i];

        if (list.dataset.collapseAfter === undefined) {
            continue;
        }

        const collapseAfter = parseInt(list.dataset.collapseAfter);

        const existingButton = list.nextElementSibling && list.nextElementSibling.classList.contains("expand-toggle-button")
            ? list.nextElementSibling
            : null;

        if (collapseAfter == -1) {
            if (existingButton) {
                existingButton.remove();
            }
            continue;
        }

        if (list.children.length <= collapseAfter) {
            if (existingButton) {
                existingButton.remove();
            }

            list.classList.remove("container-expanded");
            list.classList.remove("no-reveal-animation");

            for (let c = 0; c < list.children.length; c++) {
                const child = list.children[c];
                child.classList.remove("collapsible-item");
                child.style.removeProperty("animation-delay");
            }

            continue;
        }

        let button = existingButton;

        if (!button || typeof button.setExpandedState !== "function") {
            if (button) {
                button.remove();
            }

            button = attachExpandToggleButton(list);
        }

        if (!button.isConnected) {
            list.after(button);
        }

        for (let c = collapseAfter; c < list.children.length; c++) {
            const child = list.children[c];
            child.classList.add("collapsible-item");
            child.style.animationDelay = ((c - collapseAfter) * 20).toString() + "ms";
        }

        for (let c = 0; c < collapseAfter; c++) {
            const child = list.children[c];
            child.classList.remove("collapsible-item");
            child.style.removeProperty("animation-delay");
        }
    }
}

function setupCollapsibleGrids() {
    const collapsibleGridElements = document.querySelectorAll(".cards-grid.collapsible-container");

    if (collapsibleGridElements.length == 0) {
        return;
    }

    for (let i = 0; i < collapsibleGridElements.length; i++) {
        const gridElement = collapsibleGridElements[i];

        if (gridElement.dataset.collapseAfterRows === undefined) {
            continue;
        }

        const collapseAfterRows = parseInt(gridElement.dataset.collapseAfterRows);

        const existingButton = gridElement.nextElementSibling && gridElement.nextElementSibling.classList.contains("expand-toggle-button")
            ? gridElement.nextElementSibling
            : null;

        if (collapseAfterRows == -1) {
            if (existingButton) {
                existingButton.remove();
            }
            continue;
        }

        let button = existingButton;

        if (!button || typeof button.setExpandedState !== "function") {
            if (button) {
                button.remove();
            }

            button = attachExpandToggleButton(gridElement);
        }

        const getCardsPerRow = () => {
            return getComputedStyle(gridElement).gridTemplateColumns.replace(/\[[^\]]*\]/g, "").trim().split(/\s+/).length;
        };

        let cardsPerRow;

        const applyCollapsibleItems = (cpr) => {
            const hideItemsAfterIndex = cpr * collapseAfterRows;

            if (hideItemsAfterIndex >= gridElement.children.length) {
                button.style.display = "none";
            } else {
                button.style.removeProperty("display");
            }

            let row = 0;

            for (let i = 0; i < gridElement.children.length; i++) {
                const child = gridElement.children[i];

                if (i >= hideItemsAfterIndex) {
                    child.classList.add("collapsible-item");
                    child.style.animationDelay = (row * 40).toString() + "ms";

                    if (i % cpr + 1 == cpr) {
                        row++;
                    }
                } else {
                    child.classList.remove("collapsible-item");
                    child.style.removeProperty("animation-delay");
                }
            }
        };

        const resolveCollapsibleItems = () => requestAnimationFrame(() => applyCollapsibleItems(cardsPerRow));

        const syncCardsPerRow = getCardsPerRow();
        if (!isNaN(syncCardsPerRow) && syncCardsPerRow > 0) {
            cardsPerRow = syncCardsPerRow;
            applyCollapsibleItems(cardsPerRow);
        }

        // This runs page wide on every widget update
        if (gridElement._collapsibleResizeObserver) {
            gridElement._collapsibleResizeObserver.disconnect();
        }

        const observer = new ResizeObserver(() => {
            if (!isElementVisible(gridElement)) {
                return;
            }

            const newCardsPerRow = getCardsPerRow();

            if (cardsPerRow == newCardsPerRow) {
                return;
            }

            cardsPerRow = newCardsPerRow;
            resolveCollapsibleItems();
        });

        gridElement._collapsibleResizeObserver = observer;

        if (pageSetupComplete) {
            observer.observe(gridElement);
        } else {
            afterContentReady(() => observer.observe(gridElement));
        }
    }
}

const contentReadyCallbacks = [];
let pageSetupComplete = false;
let dynamicRelativeTimeInitialized = false;

function afterContentReady(callback) {
    contentReadyCallbacks.push(callback);
}

const weekDayNames = ['Sunday', 'Monday', 'Tuesday', 'Wednesday', 'Thursday', 'Friday', 'Saturday'];
const monthNames = ['January', 'February', 'March', 'April', 'May', 'June', 'July', 'August', 'September', 'October', 'November', 'December'];

function makeSettableTimeElement(element, hourFormat) {
    const fragment = document.createDocumentFragment();
    const hour = document.createElement('span');
    const minute = document.createElement('span');
    const amPm = document.createElement('span');
    fragment.append(hour, document.createTextNode(':'), minute);

    if (hourFormat == '12h') {
        fragment.append(document.createTextNode(' '), amPm);
    }

    element.append(fragment);

    return (date) => {
        const hours = date.getHours();

        if (hourFormat == '12h') {
            amPm.textContent = hours < 12 ? 'AM' : 'PM';
            hour.textContent = hours % 12 || 12;
        } else {
            hour.textContent = hours < 10 ? '0' + hours : hours;
        }

        const minutes = date.getMinutes();
        minute.textContent = minutes < 10 ? '0' + minutes : minutes;
    };
};

function timeInZone(now, zone) {
    let timeInZone;

    try {
        timeInZone = new Date(now.toLocaleString('en-US', { timeZone: zone }));
    } catch (e) {
        // TODO: indicate to the user that this is an invalid timezone
        console.error(e);
        timeInZone = now
    }

    const diffInMinutes = Math.round((timeInZone.getTime() - now.getTime()) / 1000 / 60);

    return { time: timeInZone, diffInMinutes: diffInMinutes };
}

function zoneDiffText(diffInMinutes) {
    if (diffInMinutes == 0) {
        return "";
    }

    const sign = diffInMinutes < 0 ? "-" : "+";
    const signText = diffInMinutes < 0 ? "behind" : "ahead";

    diffInMinutes = Math.abs(diffInMinutes);

    const hours = Math.floor(diffInMinutes / 60);
    const minutes = diffInMinutes % 60;
    const hourSuffix = hours == 1 ? "" : "s";

    if (minutes == 0) {
        return { text: `${sign}${hours}h`, title: `${hours} hour${hourSuffix} ${signText}` };
    }

    if (hours == 0) {
        return { text: `${sign}${minutes}m`, title: `${minutes} minutes ${signText}` };
    }

    return { text: `${sign}${hours}h~`, title: `${hours} hour${hourSuffix} and ${minutes} minutes ${signText}` };
}

const clockUpdaters = new Map();
let clockTimerStarted = false;

function tickClocks() {
    const now = new Date();

    for (const [clock, updateClock] of clockUpdaters) {
        if (!clock.isConnected) {
            clockUpdaters.delete(clock);
            continue;
        }

        updateClock(now);
    }

    setTimeout(tickClocks, (60 - now.getSeconds()) * 1000);
}

function setupClocks() {
    const clocks = document.getElementsByClassName('clock');

    if (clocks.length == 0) {
        return;
    }

    for (var i = 0; i < clocks.length; i++) {
        const clock = clocks[i];

        if (clock.dataset.clockReady !== undefined) {
            continue;
        }

        const updateCallbacks = [];
        const hourFormat = clock.dataset.hourFormat;
        const localTimeContainer = clock.querySelector('[data-local-time]');
        const localDateElement = localTimeContainer.querySelector('[data-date]');
        const localWeekdayElement = localTimeContainer.querySelector('[data-weekday]');
        const localYearElement = localTimeContainer.querySelector('[data-year]');
        const timeZoneContainers = clock.querySelectorAll('[data-time-in-zone]');

        const setLocalTime = makeSettableTimeElement(
            localTimeContainer.querySelector('[data-time]'),
            hourFormat
        );

        updateCallbacks.push((now) => {
            setLocalTime(now);
            localDateElement.textContent = now.getDate() + ' ' + monthNames[now.getMonth()];
            localWeekdayElement.textContent = weekDayNames[now.getDay()];
            localYearElement.textContent = now.getFullYear();
        });

        for (var z = 0; z < timeZoneContainers.length; z++) {
            const timeZoneContainer = timeZoneContainers[z];
            const diffElement = timeZoneContainer.querySelector('[data-time-diff]');

            const setZoneTime = makeSettableTimeElement(
                timeZoneContainer.querySelector('[data-time]'),
                hourFormat
            );

            updateCallbacks.push((now) => {
                const { time, diffInMinutes } = timeInZone(now, timeZoneContainer.dataset.timeInZone);
                setZoneTime(time);
                const { text, title } = zoneDiffText(diffInMinutes);
                diffElement.textContent = text;
                diffElement.title = title;
            });
        }

        const updateClock = (now) => {
            for (var c = 0; c < updateCallbacks.length; c++)
                updateCallbacks[c](now);
        };

        clockUpdaters.set(clock, updateClock);
        updateClock(new Date());
        clock.dataset.clockReady = '';
    }

    if (!clockTimerStarted) {
        clockTimerStarted = true;
        setTimeout(tickClocks, (60 - new Date().getSeconds()) * 1000);
    }
}

async function setupCalendars() {
    const elems = Array.from(document.getElementsByClassName("calendar"));
    if (elems.length == 0) return;

    // TODO: implement prefetching, currently loads as a nasty waterfall of requests
    const calendar = await import ('./calendar.js');

    for (let i = 0; i < elems.length; i++)
        calendar.default(elems[i]);
}

async function setupTodos() {
    const elems = Array.from(document.getElementsByClassName("todo"));
    if (elems.length == 0) return;

    const todo = await import ('./todo.js');

    for (let i = 0; i < elems.length; i++){
        todo.default(elems[i]);
    }
}

async function setupStopwatches() {
    const elems = document.getElementsByClassName("stopwatch");
    if (elems.length == 0) return;

    const stopwatch = await import('./stopwatch.js');

    for (let i = 0; i < elems.length; i++)
        stopwatch.default(elems[i]);
}

function setupTruncatedElementTitles() {
    const elements = document.querySelectorAll(".text-truncate, .single-line-titles .title, .text-truncate-2-lines, .text-truncate-3-lines");

    if (elements.length == 0) {
        return;
    }

    for (let i = 0; i < elements.length; i++) {
        const element = elements[i];
        if (element.getAttribute("title") === null)
            element.title = element.innerText.trim().replace(/\s+/g, " ");
    }
}

const THEME_STORAGE_KEY = "dynacat-theme";

function persistTheme(key, css, scheme) {
    try {
        localStorage.setItem(THEME_STORAGE_KEY, JSON.stringify({ key: key, css: css, scheme: scheme }));
    } catch (e) {}
}

async function changeTheme(key, onChanged) {
    const themeStyleElem = find("#theme-style");

    const response = await fetch(`${pageData.baseURL}/api/set-theme/${key}`, {
        method: "POST",
    });

    if (response.status != 200) {
        alert("Failed to set theme: " + response.statusText);
        return;
    }
    const newThemeStyle = await response.text();
    const scheme = response.headers.get("X-Scheme");

    const tempStyle = elem("style")
        .html("* { transition: none !important; }")
        .appendTo(document.head);

    themeStyleElem.html(newThemeStyle);
    document.documentElement.setAttribute("data-theme", key);
    if (scheme) document.documentElement.setAttribute("data-scheme", scheme);
    persistTheme(key, newThemeStyle, scheme);
    typeof onChanged == "function" && onChanged();
    setTimeout(() => { tempStyle.remove(); }, 10);
}

function initThemePicker() {
    const themeChoicesInMobileNav = find(".mobile-navigation .theme-choices");
    if (!themeChoicesInMobileNav) return;

    const themeChoicesInHeader = find(".header-container .theme-choices");

    if (themeChoicesInHeader) {
        themeChoicesInHeader.replaceWith(
            themeChoicesInMobileNav.cloneNode(true)
        );
    }

    const presetElems = findAll(".theme-choices .theme-preset");
    let themePreviewElems = document.getElementsByClassName("current-theme-preview");
    let isLoading = false;

    function markCurrentPreset(themeKey) {
        let matched = null;
        presetElems.forEach((e) => {
            e.classList.remove("current");
            if (e.dataset.key == themeKey) matched = e;
        });
        if (!matched) return;

        Array.from(themePreviewElems).forEach((preview) => {
            const slot = preview.querySelector(".theme-preset");
            if (slot) slot.replaceWith(matched.cloneNode(true));
        });
        matched.classList.add("current");
    }

    presetElems.forEach((presetElement) => {
        const themeKey = presetElement.dataset.key;

        if (themeKey === undefined) {
            return;
        }

        if (themeKey == pageData.theme) {
            presetElement.classList.add("current");
        }

        presetElement.addEventListener("click", () => {
            if (themeKey == pageData.theme) return;
            if (isLoading) return;

            isLoading = true;
            changeTheme(themeKey, function() {
                isLoading = false;
                pageData.theme = themeKey;
                markCurrentPreset(themeKey);
            });
        });
    })

    window.addEventListener("storage", (e) => {
        if (e.key !== THEME_STORAGE_KEY || !e.newValue) return;

        let stored;
        try { stored = JSON.parse(e.newValue); } catch (err) { return; }
        if (!stored || !stored.key || stored.key == pageData.theme) return;

        const themeStyleElem = find("#theme-style");
        if (themeStyleElem && typeof stored.css == "string") themeStyleElem.html(stored.css);
        document.documentElement.setAttribute("data-theme", stored.key);
        if (stored.scheme) document.documentElement.setAttribute("data-scheme", stored.scheme);
        pageData.theme = stored.key;
        markCurrentPreset(stored.key);
    });
}

function initDesktopNavigationAutoshow() {
    const navContainer = document.querySelector(".header-container-navigation-hover");
    if (!navContainer) {
        return;
    }

    const navAutoshowKey = "dynacat-nav-autoshow";
    const navLinks = navContainer.querySelectorAll(".nav-item");

    let shouldAutoshow = false;
    try {
        shouldAutoshow = sessionStorage.getItem(navAutoshowKey) === "1";
        if (shouldAutoshow) {
            sessionStorage.removeItem(navAutoshowKey);
        }
    } catch (e) {
        shouldAutoshow = false;
    }

    if (shouldAutoshow) {
        navContainer.classList.add("nav-autoshow");

        const hide = () => {
            navContainer.classList.remove("nav-autoshow");
            window.removeEventListener("mousemove", hide, { capture: true });
            window.removeEventListener("scroll", hide, { capture: true });
            navContainer.removeEventListener("mouseleave", hide, { capture: true });
        }

        window.addEventListener("mousemove", hide, { passive: true, once: true, capture: true });
        window.addEventListener("scroll", hide, { passive: true, once: true, capture: true });
        navContainer.addEventListener("mouseleave", hide, { once: true, capture: true });
        setTimeout(() => {
            hide();
        }, 1800);
    }

    for (let i = 0; i < navLinks.length; i++) {
        const navLink = navLinks[i];
        navLink.addEventListener("click", () => {
            try {
                sessionStorage.setItem(navAutoshowKey, "1");
            } catch (e) {
                return;
            }
        });
    }
}

async function setupPage() {
    initDesktopNavigationAutoshow();

    initThemePicker();

    if (pageData.serverTheme !== undefined && pageData.serverTheme !== pageData.theme) {
        fetch(`${pageData.baseURL}/api/set-theme/${pageData.theme}`, { method: "POST" }).catch(() => {});
    }

    const pageElement = document.getElementById("page");
    const pageContentElement = document.getElementById("page-content");
    const loadingContainer = document.getElementById("page-loading-container");
    const loadingMessage = document.getElementById("page-loading-message");

    let pageContent = "";
    while (true) {
        const response = await fetchPageContent(pageData);

        if (!response.isCacheBuilding) {
            if (loadingContainer) {
                loadingContainer.classList.remove("cache-building");
            }
            pageContent = response.content;
            break;
        }

        if (loadingContainer) {
            loadingContainer.classList.add("cache-building");
        }
        if (loadingMessage) {
            loadingMessage.textContent = "Building cache...";
        }

        await new Promise(resolve => setTimeout(resolve, 1000));
    }

    pageContentElement.innerHTML = pageContent;

    try {
        setupPopovers();
        setupClocks()
        await setupCalendars();
        await setupTodos();
        await setupStopwatches();
        setupCarousels();
        setupKeybinds();
        setupSearchBoxes();
        setupCollapsibleLists();
        setupCollapsibleGrids();
        setupGroups();
        setupMasonries();
        setupDynamicRelativeTime();
        setupImageFallbacks();
        setupLazyImages();
        setupPlayingProgressUpdater();
    } finally {
        pageElement.classList.add("content-ready");
        pageElement.setAttribute("aria-busy", "false");

        const footerElement = document.querySelector("footer.footer");
        if (footerElement) {
            footerElement.classList.add("content-ready");
        }

        for (let i = 0; i < contentReadyCallbacks.length; i++) {
            contentReadyCallbacks[i]();
        }

        pageSetupComplete = true;
        _initSSE();

        setTimeout(() => {
            setupTruncatedElementTitles();
        }, 50);

        setTimeout(() => {
            document.body.classList.add("page-columns-transitioned");
        }, 300);
    }
}

async function fetchWidgetContent(widgetElement) {
    const widgetId = widgetElement.dataset.widgetId;
    if (!widgetId) {
        return null;
    }

    try {
        const response = await fetch(`${pageData.baseURL}/api/widgets/${widgetId}/content/`);
        if (!response.ok) {
            throw new Error(`Widget content request failed (${response.status})`);
        }

        const widgetHtml = await response.text();
        const tempDiv = document.createElement("div");
        tempDiv.innerHTML = widgetHtml;

        return tempDiv.querySelector(`.widget[data-widget-id="${widgetId}"]`);
    } catch (error) {
        console.error('Failed to fetch widget content:', error);
        return null;
    }
}

async function updateWidget(widgetElement) {
    setupUserScrollIntentTracking();

    const refreshStartedAt = nowMs();
    const widgetTopBefore = widgetElement.getBoundingClientRect().top;
    const collapsibleContainerStates = getCollapsibleContainerStates(widgetElement);
    const groupTabStates = getGroupTabStates(widgetElement);
    const newWidget = await fetchWidgetContent(widgetElement);

    if (newWidget) {
        if (newWidget.dataset.widgetHidden === "true") {
            widgetElement.dataset.widgetHidden = "true";
        } else {
            widgetElement.removeAttribute("data-widget-hidden");
        }

        syncWidgetUpdateInterval(widgetElement, newWidget);
    }

    if (newWidget && widgetElement.outerHTML !== newWidget.outerHTML) {
        const oldContent = widgetElement.querySelector('.widget-content');
        const newContent = newWidget.querySelector('.widget-content');

        if (oldContent && newContent) {
            const savedInputs = {};
            for (const input of oldContent.querySelectorAll('input[id]')) {
                if (input.value) savedInputs[input.id] = input.value;
            }

            oldContent.querySelectorAll('.calendar').forEach(c => c.component?.suspend?.());
            updateContentPreservingImages(oldContent, newContent);

            for (const [id, value] of Object.entries(savedInputs)) {
                const input = newContent.querySelector('#' + id);
                if (input) input.value = value;
            }

            restoreGroupTabStates(widgetElement, groupTabStates);

            const oldHeader = widgetElement.querySelector('.widget-header');
            const newHeader = newWidget.querySelector('.widget-header');
            if (oldHeader && newHeader && oldHeader.innerHTML !== newHeader.innerHTML) {
                oldHeader.innerHTML = newHeader.innerHTML;
            }

            const callbacksIndexBefore = contentReadyCallbacks.length;

            setupClocks();
            await setupCalendars().catch(error => console.error('Calendar setup failed', error));
            setupPopovers();
            setupCarousels();
            setupCollapsibleLists();
            setupCollapsibleGrids();
            setupGroups();
            setupMasonries();
            setupDynamicRelativeTime();
            setupImageFallbacks();
            setupLazyImages();
            setupTruncatedElementTitles();

            const newCallbacks = contentReadyCallbacks.splice(callbacksIndexBefore);
            for (const cb of newCallbacks) {
                cb();
            }

            restoreCollapsibleContainerStates(widgetElement, collapsibleContainerStates);
            setupPlayingProgressUpdater();
            setupPlayingThumbnailCropping();
            notifyWidgetUpdated(widgetElement);

            const widgetTopAfter = widgetElement.getBoundingClientRect().top;
            const topDelta = widgetTopAfter - widgetTopBefore;
            const userScrolledDuringRefresh = lastUserScrollIntentAt > refreshStartedAt;

            if (!userScrolledDuringRefresh && Math.abs(topDelta) > 1) {
                window.scrollBy({ top: topDelta, behavior: 'auto' });
            }
        }
    }
}

function updateContentPreservingImages(oldContent, newContent) {
    const oldImages = Array.from(oldContent.querySelectorAll('img[loading="lazy"]'));
    const newImages = Array.from(newContent.querySelectorAll('img[loading="lazy"]'));
    const imageMap = new Map();

    for (const img of oldImages) {
        if (!imageMap.has(img.src)) {
            imageMap.set(img.src, []);
        }
        imageMap.get(img.src).push(img);
    }

    for (const newImg of newImages) {
        const queue = imageMap.get(newImg.src);
        if (queue && queue.length > 0) {
            const oldImg = queue.shift();
            for (const attr of newImg.attributes) {
                if (attr.name !== 'src' && attr.name !== 'class') {
                    oldImg.setAttribute(attr.name, attr.value);
                }
            }
            newImg.replaceWith(oldImg);
        }
    }

    oldContent.replaceWith(newContent);
}

function syncWidgetUpdateInterval(widgetElement, newWidget) {
    const newInterval = newWidget.dataset.updateInterval;

    if (newInterval === undefined) {
        return;
    }

    if (widgetElement.dataset.updateInterval === newInterval) {
        return;
    }

    widgetElement.dataset.updateInterval = newInterval;

    const ms = parseInt(newInterval, 10);
    const state = widgetPollingStates.get(widgetElement);
    if (state && !isNaN(ms) && ms > 0) {
        state.intervalMs = ms;
    }
}

function notifyWidgetUpdated(widgetElement) {
    widgetElement.dispatchEvent(new CustomEvent('dynacat:widget-updated', {
        bubbles: true,
        detail: {
            widget: widgetElement,
            widgetId: widgetElement.dataset.widgetId || null,
        },
    }));
}

function nowMs() {
    return Date.now();
}

let userScrollIntentTrackingInitialized = false;
let lastUserScrollIntentAt = 0;

function setupUserScrollIntentTracking() {
    if (userScrollIntentTrackingInitialized) {
        return;
    }

    const markUserScrollIntent = (event) => {
        if (event.type === "keydown") {
            const key = event.key;
            if (key !== "ArrowUp" && key !== "ArrowDown" && key !== "PageUp" && key !== "PageDown" && key !== "Home" && key !== "End" && key !== " ") {
                return;
            }
        }

        lastUserScrollIntentAt = nowMs();
    };

    window.addEventListener("wheel", markUserScrollIntent, { passive: true });
    window.addEventListener("touchmove", markUserScrollIntent, { passive: true });
    window.addEventListener("keydown", markUserScrollIntent, { passive: true });

    userScrollIntentTrackingInitialized = true;
}

function remainingDelayMs(intervalMs, lastRunAt) {
    if (lastRunAt == null) {
        return intervalMs;
    }

    const elapsed = nowMs() - lastRunAt;
    return elapsed >= intervalMs ? 0 : intervalMs - elapsed;
}

const widgetPollingStates = new Map();
let widgetPollingVisibilityListenerInitialized = false;

const playingUpdaters = new Map();

function clearPlayingUpdater(widget) {
    const state = playingUpdaters.get(widget);
    if (!state) return;
    if (state.intervalId != null) {
        clearInterval(state.intervalId);
    }
    playingUpdaters.delete(widget);
}

function formatDurationMs(ms) {
    ms = Math.max(0, Math.floor(ms));
    const totalSeconds = Math.floor(ms / 1000);
    const hours = Math.floor(totalSeconds / 3600);
    const minutes = Math.floor((totalSeconds % 3600) / 60);
    const seconds = totalSeconds % 60;

    if (hours >= 1) {
        return `${hours}:${String(minutes).padStart(2, '0')}:${String(seconds).padStart(2, '0')}`;
    }

    return `${minutes}:${String(seconds).padStart(2, '0')}`;
}

const playingSessionStates = new Map();

function _playingEstimate(state) {
    if (!state.isPlaying) return state.anchorOffset;
    return state.anchorOffset + (Date.now() - state.anchorTime);
}

function _playingRender(sess, offsetMs, durationMs) {
    const pct = durationMs > 0 ? Math.min(100, (offsetMs / durationMs) * 100) : 0;
    const fill = sess.querySelector('.playing-progress-fill');
    if (fill) fill.style.width = pct + '%';
    sess.querySelectorAll('.playing-time-pos').forEach(el => {
        el.textContent = formatDurationMs(offsetMs);
    });
}

function _playingSyncWidget(widget) {
    const DRIFT_TOLERANCE_MS = 3000;
    const sessions = widget.querySelectorAll('.playing-session[data-duration][data-offset]');
    sessions.forEach((sess, idx) => {
        const duration = Number(sess.dataset.duration || 0);
        if (!duration) return;

        const serverOffset = Number(sess.dataset.offset || 0);
        const isPlaying = sess.dataset.playing === 'true';
        const key = sess.dataset.sessionKey || (widget.dataset.widgetId + ':' + idx);

        let state = playingSessionStates.get(key);
        if (state) {
            const estimated = _playingEstimate(state);
            const drift = Math.abs(serverOffset - estimated);
            const stateChanged = state.isPlaying !== isPlaying;
            if (stateChanged || drift > DRIFT_TOLERANCE_MS) {
                state.anchorOffset = serverOffset;
                state.anchorTime = Date.now();
                state.isPlaying = isPlaying;
            }
        } else {
            state = { anchorOffset: serverOffset, anchorTime: Date.now(), isPlaying };
            playingSessionStates.set(key, state);
        }

        _playingRender(sess, Math.min(_playingEstimate(state), duration), duration);
    });
}

function _playingTickWidget(widget) {
    const sessions = widget.querySelectorAll('.playing-session[data-duration][data-offset]');
    sessions.forEach((sess, idx) => {
        const duration = Number(sess.dataset.duration || 0);
        if (!duration) return;
        const key = sess.dataset.sessionKey || (widget.dataset.widgetId + ':' + idx);
        const state = playingSessionStates.get(key);
        if (!state) return;
        _playingRender(sess, Math.min(_playingEstimate(state), duration), duration);
    });
}

function setupPlayingProgressUpdater() {
    const widgets = document.querySelectorAll('.widget[data-update-interval]');
    const seen = new Set();

    widgets.forEach(widget => {
        seen.add(widget);
        _playingSyncWidget(widget);

        if (playingUpdaters.has(widget)) return;

        const intervalId = setInterval(() => _playingTickWidget(widget), 1000);
        playingUpdaters.set(widget, { intervalId });
    });

    Array.from(playingUpdaters.keys()).forEach(widget => {
        if (!seen.has(widget)) clearPlayingUpdater(widget);
    });

    setupPlayingThumbnailCropping();
}

function setupPlayingThumbnailCropping() {
    const imgs = document.querySelectorAll('.playing-thumbnail-img');

    imgs.forEach(img => {
        const container = img.closest('.playing-thumbnail');
        const apply = () => {
            if (!img.naturalWidth || !img.naturalHeight) {
                img.classList.remove('playing-crop');
                if (container) container.classList.remove('playing-portrait');
                return;
            }

            if (img.naturalWidth > img.naturalHeight) {
                img.classList.add('playing-crop');
                if (container) container.classList.remove('playing-portrait');
            } else if (img.naturalHeight > img.naturalWidth) {
                img.classList.remove('playing-crop');
                if (container) container.classList.add('playing-portrait');
            } else {
                img.classList.remove('playing-crop');
                if (container) container.classList.remove('playing-portrait');
            }
        };

        if (img.complete) {
            apply();
        } else {
            img.addEventListener('load', apply, { once: true });
            img.addEventListener('error', () => {
                img.classList.remove('playing-crop');
                if (container) container.classList.remove('playing-portrait');
            }, { once: true });
        }
    });
}

function clearWidgetPollingTimeout(state) {
    if (state.timeoutId != null) {
        clearTimeout(state.timeoutId);
        state.timeoutId = null;
    }
}

function clearWidgetPollingState(widget) {
    const state = widgetPollingStates.get(widget);
    if (!state) {
        return;
    }

    clearWidgetPollingTimeout(state);
    widgetPollingStates.delete(widget);
}

function scheduleWidgetPolling(state, delayMs) {
    clearWidgetPollingTimeout(state);
    state.timeoutId = setTimeout(() => {
        pollWidget(state);
    }, Math.max(0, delayMs));
}

async function pollWidget(state) {
    if (state.isFetching) {
        return;
    }

    const widget = state.widget;

    if (!widget.isConnected) {
        clearWidgetPollingState(widget);
        return;
    }

    if (document.hidden) {
        return;
    }

    state.isFetching = true;
    try {
        await updateWidget(widget);
        state.lastRunAt = nowMs();
    } finally {
        state.isFetching = false;

        if (!document.hidden && widget.isConnected) {
            scheduleWidgetPolling(state, state.intervalMs);
        }
    }
}

function registerWidgetPolling(widget, intervalMs) {
    let state = widgetPollingStates.get(widget);

    if (!state) {
        state = {
            widget,
            intervalMs,
            timeoutId: null,
            isFetching: false,
            lastRunAt: nowMs(),
        };
        widgetPollingStates.set(widget, state);
    } else {
        state.intervalMs = intervalMs;
    }

    if (!document.hidden) {
        scheduleWidgetPolling(state, remainingDelayMs(state.intervalMs, state.lastRunAt));
    }
}

function handleWidgetPollingVisibilityChange() {
    if (document.hidden) {
        widgetPollingStates.forEach((state) => {
            clearWidgetPollingTimeout(state);
        });
        return;
    }

    widgetPollingStates.forEach((state, widget) => {
        if (!widget.isConnected) {
            clearWidgetPollingState(widget);
            return;
        }

        scheduleWidgetPolling(state, remainingDelayMs(state.intervalMs, state.lastRunAt));
    });
}

function setupWidgetPolling() {
    if (!pageData.dynamicUpdateEnabled) {
        return;
    }

    const pollingWidgets = document.querySelectorAll('.widget[data-update-interval]');
    const seenWidgets = new Set();

    pollingWidgets.forEach(widget => {
        const intervalMs = parseInt(widget.dataset.updateInterval, 10);

        if (isNaN(intervalMs) || intervalMs <= 0) {
            console.error('Invalid update-interval for widget:', widget.dataset.updateInterval);
            return;
        }

        seenWidgets.add(widget);
        registerWidgetPolling(widget, intervalMs);
    });

    widgetPollingStates.forEach((state, widget) => {
        if (seenWidgets.has(widget)) {
            return;
        }

        clearWidgetPollingState(widget);
    });

    if (!widgetPollingVisibilityListenerInitialized) {
        document.addEventListener("visibilitychange", handleWidgetPollingVisibilityChange);
        widgetPollingVisibilityListenerInitialized = true;
    }
}

async function applyContentUpdate() {
    // Editor cards lack widget IDs and hold unsaved state, so never reconcile them.
    if (document.body.classList.contains('editing')) return;
    setupUserScrollIntentTracking();

    const refreshStartedAt = nowMs();
    const scrollThreshold = 100;
    const wasAtBottom = (window.innerHeight + window.scrollY) >= (document.documentElement.scrollHeight - scrollThreshold);
    const anchorWidget = Array.from(document.querySelectorAll('.widget')).find(widget => {
        const rect = widget.getBoundingClientRect();
        return rect.bottom > 0 && rect.top < window.innerHeight;
    }) || null;
    const anchorTopBefore = anchorWidget ? anchorWidget.getBoundingClientRect().top : null;
    const revisionAtStart = _sseRevision;
    const response = await fetchPageContent(pageData);
    const pageContent = response.content;
    const tempDiv = document.createElement("div");
    tempDiv.innerHTML = pageContent;

    // Widget IDs change after a config reload, and SSE routes by ID, so a mismatch needs a full reload.
    const idsOf = root => Array.from(root.querySelectorAll('[data-widget-id]'), el => el.dataset.widgetId);
    const newIds = idsOf(tempDiv).join();
    if (newIds && newIds !== idsOf(document.getElementById('page-content')).join()) {
        window.location.reload();
        return;
    }
    const updatedDuringFetch = widget => [widget, ...widget.querySelectorAll('[data-widget-id]')]
        .some(el => (_sseWidgetRevisions.get(el.dataset.widgetId) || 0) > revisionAtStart);

    const realContainers = Array.from(document.querySelectorAll(".head-widgets, .page-column"));
    const tempContainers = Array.from(tempDiv.querySelectorAll(".head-widgets, .page-column"));

    let anyReplaced = false;
    const collapsibleStatesMap = new Map();
    const groupTabStatesMap = new Map();
    const updatedWidgets = [];

    for (let i = 0; i < Math.min(realContainers.length, tempContainers.length); i++) {
        const realWidgets = Array.from(realContainers[i].children);
        const tempWidgets = Array.from(tempContainers[i].children);

        for (let j = 0; j < Math.min(realWidgets.length, tempWidgets.length); j++) {
            const realWidget = realWidgets[j];
            const tempWidget = tempWidgets[j];

            collapsibleStatesMap.set(realWidget, getCollapsibleContainerStates(realWidget));
            groupTabStatesMap.set(realWidget, getGroupTabStates(realWidget));

            if (realWidget.dataset.updateInterval && realWidget.outerHTML !== tempWidget.outerHTML && !updatedDuringFetch(realWidget)) {
                const oldContent = realWidget.querySelector('.widget-content');
                const newContent = tempWidget.querySelector('.widget-content');

                if (oldContent && newContent) {
                    updateContentPreservingImages(oldContent, newContent);

                    const oldHeader = realWidget.querySelector('.widget-header');
                    const newHeader = tempWidget.querySelector('.widget-header');
                    if (oldHeader && newHeader && oldHeader.innerHTML !== newHeader.innerHTML) {
                        oldHeader.innerHTML = newHeader.innerHTML;
                    }

                    if (tempWidget.dataset.widgetHidden === "true") {
                        realWidget.dataset.widgetHidden = "true";
                    } else {
                        realWidget.removeAttribute("data-widget-hidden");
                    }

                    anyReplaced = true;
                    updatedWidgets.push(realWidget);
                }
            }
        }
    }

    if (anyReplaced) {
        const callbacksIndexBefore = contentReadyCallbacks.length;

        for (const [widget, states] of groupTabStatesMap) {
            restoreGroupTabStates(widget, states);
        }

        setupClocks();
        setupPopovers();
        setupCarousels();
        setupCollapsibleLists();
        setupCollapsibleGrids();
        setupGroups();
        setupMasonries();
        setupImageFallbacks();
        setupLazyImages();
        setupTruncatedElementTitles();
        setupPlayingThumbnailCropping();

        const newCallbacks = contentReadyCallbacks.splice(callbacksIndexBefore);
        for (const cb of newCallbacks) {
            cb();
        }

        for (const [widget, states] of collapsibleStatesMap) {
            restoreCollapsibleContainerStates(widget, states);
        }

        setupPlayingProgressUpdater();
        for (const widget of updatedWidgets) {
            notifyWidgetUpdated(widget);
        }

        const userScrolledDuringRefresh = lastUserScrollIntentAt > refreshStartedAt;

        if (!userScrolledDuringRefresh) {
            if (wasAtBottom) {
                const maxScroll = Math.max(0, document.documentElement.scrollHeight - window.innerHeight);
                if (Math.abs(window.scrollY - maxScroll) > 1) {
                    window.scrollTo({ top: maxScroll, behavior: 'auto' });
                }
            } else if (anchorWidget && anchorTopBefore != null) {
                const anchorTopAfter = anchorWidget.getBoundingClientRect().top;
                const topDelta = anchorTopAfter - anchorTopBefore;
                if (Math.abs(topDelta) > 1) {
                    window.scrollBy({ top: topDelta, behavior: 'auto' });
                }
            }
        }
    }
}

let pollingTimeout = null;
let isPollingFetchInProgress = false;
let pageLastPollAt = null;
let pagePollingVisibilityListenerInitialized = false;

function clearPagePollingTimeout() {
    if (pollingTimeout != null) {
        clearTimeout(pollingTimeout);
        pollingTimeout = null;
    }
}

function schedulePagePoll(poll, delayMs) {
    clearPagePollingTimeout();
    pollingTimeout = setTimeout(poll, Math.max(0, delayMs));
}

function startPolling() {
    if (!pageData.updateInterval || pageData.updateInterval <= 0) return;

    const poll = async () => {
        if (isPollingFetchInProgress) return;

        clearPagePollingTimeout();

        if (document.hidden) {
            return;
        }

        isPollingFetchInProgress = true;
        try {
            await applyContentUpdate();
            pageLastPollAt = nowMs();
        } finally {
            isPollingFetchInProgress = false;
            if (!document.hidden) {
                schedulePagePoll(poll, pageData.updateInterval);
            }
        }
    };

    const handlePagePollingVisibilityChange = () => {
        if (document.hidden) {
            clearPagePollingTimeout();
        } else {
            if (pageLastPollAt == null) {
                poll();
                return;
            }

            schedulePagePoll(poll, remainingDelayMs(pageData.updateInterval, pageLastPollAt));
        }
    };

    if (!pagePollingVisibilityListenerInitialized) {
        document.addEventListener("visibilitychange", handlePagePollingVisibilityChange);
        pagePollingVisibilityListenerInitialized = true;
    }

    poll();
}

window.dynacatRefreshWidget = async function(widgetId) {
    const widget = document.querySelector(`.widget[data-widget-id="${widgetId}"]`);
    if (widget) {
        await updateWidget(widget);
        return;
    }

    _dynacatFetchAndApplyWidget(widgetId);
};

function _dynacatFetchAndApplyWidget(widgetId) {
    const url = `${pageData.baseURL}/api/widgets/${widgetId}/content/`;
    fetch(url, { credentials: 'include' })
        .then(r => r.ok ? r.text() : Promise.reject(r.status))
        .then(html => _applyWidgetUpdate(widgetId, html))
        .catch(err => console.error('Widget refresh failed', widgetId, err));
}

function _applyWidgetUpdate(widgetId, html) {
    const target = document.querySelector(`.widget[data-widget-id="${widgetId}"]`);
    if (!target) return;
    _sseWidgetRevisions.set(String(widgetId), ++_sseRevision);

    const collapsibleContainerStates = getCollapsibleContainerStates(target);
    const groupTabStates = getGroupTabStates(target);
    const htmlElem = document.documentElement;
    const prevAnchor = htmlElem.style.overflowAnchor;
    htmlElem.style.overflowAnchor = 'none';

    try {
        target.querySelectorAll('.calendar').forEach(c => c.component?.suspend?.());
        Idiomorph.morph(target, html, { morphStyle: 'outerHTML' });

        const liveTarget = document.querySelector(`.widget[data-widget-id="${widgetId}"]`);
        if (!liveTarget) return;

        setupCollapsibleLists();
        setupCollapsibleGrids();

        if (collapsibleContainerStates?.length) {
            restoreCollapsibleContainerStates(liveTarget, collapsibleContainerStates);
        }

        const lazyImages = liveTarget.querySelectorAll('img[loading=lazy]');
        for (let i = 0; i < lazyImages.length; i++) {
            const img = lazyImages[i];
            if (img.complete && img.naturalHeight > 0) {
                img.classList.add('cached', 'finished-transition');
                img.dataset.lazyInitialized = 'true';
            }
        }

        restoreGroupTabStates(liveTarget, groupTabStates);

        const groupContents = liveTarget.querySelectorAll('.widget-group-content');
        for (let i = 0; i < groupContents.length; i++) {
            groupContents[i].style.animation = 'none';
        }

        _runPostSettleSetup();
        notifyWidgetUpdated(liveTarget);

    } finally {
        htmlElem.style.overflowAnchor = prevAnchor;
    }
}

function _runPostSettleSetup() {
    setupClocks();
    setupCalendars();
    setupPopovers();
    setupCarousels();
    setupGroups();
    setupMasonries();
    setupDynamicRelativeTime();
    setupImageFallbacks();
    setupLazyImages();
    setupTruncatedElementTitles();
    setupPlayingProgressUpdater();
    setupPlayingThumbnailCropping();
}

let _sseSource = null;
let _intentionallyClosed = false;
let _sseRevision = 0;
const _sseWidgetRevisions = new Map();

function _closeSSE() {
    if (_sseSource) {
        _intentionallyClosed = true;
        _sseSource.close();
        _sseSource = null;
    }
}

function _initSSE() {
    if (!pageData.dynamicUpdateEnabled) {
        return;
    }

    const url = `${pageData.baseURL}/api/sse/updates`;
    _sseSource = new EventSource(url, { withCredentials: true });

    _sseSource.addEventListener('widget-update', function(event) {
        try {
            const data = JSON.parse(event.data);
            _applyWidgetUpdate(data.widgetId, data.html);
        } catch (e) {
            console.error('SSE parse error', e);
        }
    });

    _sseSource.onopen = function() {
        _sseUpRetried = false;
        if (!_sseLost) return;
        _sseLost = false;
        _sseFailures = 0;
        _setSSEBanner(false);
        applyContentUpdate().catch(err => console.error('Content refresh after reconnect failed', err));
    };

    _sseSource.onerror = function() {
        if (_intentionallyClosed) {
            return;
        }
        _sseLost = true;
        if (!_sseBannerTimer && !document.querySelector('.live-updates-banner')) {
            _sseBannerTimer = setTimeout(() => _setSSEBanner(true), 5000);
        }
        if (this.readyState === EventSource.CLOSED) {
            this.close();
            _recoverSSE();
        }
    };
}

let _sseLost = false;
let _sseFailures = 0;
let _sseUpRetried = false;
let _sseBannerTimer = null;

function _setSSEBanner(show) {
    clearTimeout(_sseBannerTimer);
    _sseBannerTimer = null;
    const banner = document.querySelector('.live-updates-banner');
    if (!show || banner) {
        if (!show) banner?.remove();
        return;
    }
    const el = document.createElement('div');
    el.className = 'live-updates-banner';
    el.setAttribute('role', 'status');
    el.textContent = 'Live updates paused. Reconnecting…';
    document.body.appendChild(el);
}

// A closed stream can mean a gateway error or an expired session, so probe the origin before deciding.
function _recoverSSE() {
    fetch(`${pageData.baseURL}/api/healthz`, { cache: 'no-store' })
        .then(r => r.ok, () => false)
        .then(up => {
            if (up) {
                // Origin is up but the stream keeps closing, so reload to let the server redirect to login.
                if (_sseUpRetried) return window.location.reload();
                _sseUpRetried = true;
                return _initSSE();
            }
            _sseUpRetried = false;
            setTimeout(_recoverSSE, Math.min(30000, 1000 * 2 ** _sseFailures++));
        });
}

window.addEventListener('beforeunload', _closeSSE);

window.dynacatSetupPopovers = setupPopovers;
window.dynacatSetupCollapsibleLists = setupCollapsibleLists;

function fetchLazyWidgets() {
    document.querySelectorAll('.widget[data-lazy-load]').forEach(widget => {
        updateWidget(widget);
    });
}

setupPage().then(() => {
    startPolling();
    setupWidgetPolling();
    fetchLazyWidgets();
});
