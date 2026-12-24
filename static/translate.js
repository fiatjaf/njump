// Adds a "Translate" link next to the date of a note, which swaps the text of
// the post body (the [itemprop="articleBody"] element) for its translation into
// the visitor's browser language, and back.
// Only text nodes are replaced, so links, images and markup stay as they are.
// Requests go through njump's own /njump/translate endpoint, which keeps the API
// credentials secret and avoids CORS.
;(function () {
  // per request limits, the same as in translate.go
  var MAX_CHARS = 5000
  var MAX_SEGMENTS = 128

  // common words that tell languages in the latin script apart
  var COMMON_WORDS = {
    en: 'the and is are was of to in that it for you with this have not be on',
    es: 'el la los las de que y en un una es por con para no se del como',
    pt: 'o a os as de que e em um uma é não com para do da por mais',
    fr: 'le la les de des et est un une que pas pour dans je vous ce sur avec',
    de: 'der die das und ist nicht ein eine ich zu den mit auf für von es sie wir',
    it: 'il la di che e un una è non per con sono del della gli le si ma'
  }

  var content = document.querySelector('[itemprop="articleBody"]')
  var date = document.querySelector('[itemprop="dateCreated"]')
  if (!content || !date) return

  var target = (navigator.language || navigator.userLanguage || 'en')
    .split('-')[0]
    .toLowerCase()

  var segments = collectSegments()
  if (!segments.length) return
  var text = segments
    .map(function (s) {
      return s.text
    })
    .join('\n')
  if (detectLanguage(text) === target) return

  var link = document.createElement('button')
  link.type = 'button'
  link.className =
    'njump-translate print:hidden cursor-pointer underline underline-offset-2 hover:text-strongpink'
  link.textContent = 'Translate'
  date.prepend(link, ' · ')

  var originalLang = content.getAttribute('lang')
  var translations = null
  var translated = false

  link.addEventListener('click', function () {
    if (translated) {
      show(false)
      return
    }
    if (translations) {
      show(true)
      return
    }

    link.disabled = true
    link.textContent = 'Translating…'
    fetchTranslations()
      .then(function (result) {
        translations = result
        show(true)
      })
      .catch(function (err) {
        console.error('njump translate:', err)
        link.textContent = 'Translation failed, try again'
      })
      .finally(function () {
        link.disabled = false
      })
  })

  function show(translation) {
    segments.forEach(function (s, i) {
      s.node.nodeValue =
        translation && i < translations.length
          ? s.before + translations[i] + s.after
          : s.original
    })
    if (translation) content.setAttribute('lang', target)
    else if (originalLang === null) content.removeAttribute('lang')
    else content.setAttribute('lang', originalLang)
    translated = translation
    link.textContent = translation ? 'Show original' : 'Translate'
  }

  // text past the limits is left untranslated
  function fetchTranslations() {
    var q = []
    var chars = 0
    for (var i = 0; i < segments.length && i < MAX_SEGMENTS; i++) {
      chars += segments[i].text.length
      if (chars > MAX_CHARS) break
      q.push(segments[i].text)
    }
    if (!q.length) return Promise.reject(new Error('text is too long'))

    return fetch('/njump/translate', {
      method: 'POST',
      headers: {'Content-Type': 'application/json'},
      body: JSON.stringify({q: q, target: target})
    })
      .then(function (r) {
        if (!r.ok) throw new Error('HTTP ' + r.status)
        return r.json()
      })
      .then(function (data) {
        var result = data.translatedText
        if (!Array.isArray(result) || result.length !== q.length)
          throw new Error('unexpected response')
        return result
      })
  }

  function collectSegments() {
    var found = []
    var walker = document.createTreeWalker(content, NodeFilter.SHOW_TEXT)
    while (walker.nextNode()) {
      var node = walker.currentNode
      var trimmed = node.nodeValue.trim()
      if (!/\p{L}/u.test(trimmed)) continue
      var parent = node.parentElement
      if (parent.closest('script, style, code, pre, [itemprop="mentions"]'))
        continue
      // bare URLs, usernames and hashtags
      if (parent.closest('a') && !/\s/.test(trimmed)) continue
      var start = node.nodeValue.indexOf(trimmed)
      found.push({
        node: node,
        original: node.nodeValue,
        text: trimmed,
        before: node.nodeValue.slice(0, start),
        after: node.nodeValue.slice(start + trimmed.length)
      })
    }
    return found
  }

  // returns the language of the text, or '' when not sure
  function detectLanguage(text) {
    text = text.replace(/https?:\/\/\S+/g, ' ').toLowerCase()
    var letters = count(/\p{L}/gu)
    var kana = count(/[\p{Script=Hiragana}\p{Script=Katakana}]/gu)
    var han = count(/\p{Script=Han}/gu)

    // kanji alone could be chinese as well
    if (kana && (kana + han) / letters > 0.5) return 'ja'
    if (count(/\p{Script=Hangul}/gu) / letters > 0.5) return 'ko'
    if (count(/\p{Script=Thai}/gu) / letters > 0.5) return 'th'
    if (count(/\p{Script=Greek}/gu) / letters > 0.5) return 'el'
    if (count(/\p{Script=Latin}/gu) / letters < 0.8) return ''

    var words = text.match(/\p{L}+/gu) || []
    var scores = Object.keys(COMMON_WORDS)
      .map(function (lang) {
        var common = COMMON_WORDS[lang].split(' ')
        var hits = words.filter(function (w) {
          return common.indexOf(w) !== -1
        }).length
        return {lang: lang, hits: hits}
      })
      .sort(function (a, b) {
        return b.hits - a.hits
      })
    var best = scores[0]
    if (
      best.hits >= 3 &&
      best.hits / words.length >= 0.15 &&
      best.hits >= scores[1].hits * 1.5
    )
      return best.lang
    return ''

    function count(re) {
      return (text.match(re) || []).length
    }
  }
})()
