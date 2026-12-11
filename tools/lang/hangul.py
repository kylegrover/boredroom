#!/usr/bin/env python3
"""Build the hangul pack's notes.jsonl. Romanization follows the Revised
Romanization of Korean. Run: python3 tools/lang/hangul.py packs/hangul"""
import json, sys, os

CONS = [  # letter, key, name, sound
    ("ㄱ", "giyeok", "giyeok", "g/k"), ("ㄴ", "nieun", "nieun", "n"),
    ("ㄷ", "digeut", "digeut", "d/t"), ("ㄹ", "rieul", "rieul", "r/l"),
    ("ㅁ", "mieum", "mieum", "m"), ("ㅂ", "bieup", "bieup", "b/p"),
    ("ㅅ", "siot", "siot", "s"), ("ㅇ", "ieung", "ieung", "silent / ng"),
    ("ㅈ", "jieut", "jieut", "j"), ("ㅊ", "chieut", "chieut", "ch"),
    ("ㅋ", "kieuk", "kieuk", "k"), ("ㅌ", "tieut", "tieut", "t"),
    ("ㅍ", "pieup", "pieup", "p"), ("ㅎ", "hieut", "hieut", "h"),
]
DOUBLE = [
    ("ㄲ", "ssanggiyeok", "ssang-giyeok", "kk"), ("ㄸ", "ssangdigeut", "ssang-digeut", "tt"),
    ("ㅃ", "ssangbieup", "ssang-bieup", "pp"), ("ㅆ", "ssangsiot", "ssang-siot", "ss"),
    ("ㅉ", "ssangjieut", "ssang-jieut", "jj"),
]
VOWELS = [("ㅏ", "a"), ("ㅑ", "ya"), ("ㅓ", "eo"), ("ㅕ", "yeo"), ("ㅗ", "o"),
          ("ㅛ", "yo"), ("ㅜ", "u"), ("ㅠ", "yu"), ("ㅡ", "eu"), ("ㅣ", "i")]
COMPOUND = [("ㅐ", "ae"), ("ㅒ", "yae"), ("ㅔ", "e"), ("ㅖ", "ye"), ("ㅘ", "wa"),
            ("ㅙ", "wae"), ("ㅚ", "oe"), ("ㅝ", "wo"), ("ㅞ", "we"), ("ㅟ", "wi"), ("ㅢ", "ui")]

# Unicode syllable composition: initial and medial indexes.
L = "ㄱㄲㄴㄷㄸㄹㅁㅂㅃㅅㅆㅇㅈㅉㅊㅋㅌㅍㅎ"
V = "ㅏㅐㅑㅒㅓㅔㅕㅖㅗㅘㅙㅚㅛㅜㅝㅞㅟㅠㅡㅢㅣ"
INIT_RR = {"ㄱ": "g", "ㄴ": "n", "ㄷ": "d", "ㄹ": "r", "ㅁ": "m", "ㅂ": "b", "ㅅ": "s",
           "ㅇ": "", "ㅈ": "j", "ㅊ": "ch", "ㅋ": "k", "ㅌ": "t", "ㅍ": "p", "ㅎ": "h"}

def compose(l, v):
    return chr(0xAC00 + (L.index(l) * 21 + V.index(v)) * 28)

WORDS = [  # hangul, romanization, meaning, topic
    ("안녕하세요", "annyeonghaseyo", "hello", "greetings"),
    ("감사합니다", "gamsahamnida", "thank you", "greetings"),
    ("네", "ne", "yes", "greetings"),
    ("아니요", "aniyo", "no", "greetings"),
    ("사랑", "sarang", "love", "basics"),
    ("친구", "chingu", "friend", "people"),
    ("사람", "saram", "person", "people"),
    ("이름", "ireum", "name", "people"),
    ("학교", "hakgyo", "school", "places"),
    ("집", "jip", "house, home", "places"),
    ("한국", "hanguk", "Korea", "places"),
    ("한국어", "hangugeo", "the Korean language", "basics"),
    ("물", "mul", "water", "food"),
    ("밥", "bap", "cooked rice; a meal", "food"),
    ("커피", "keopi", "coffee", "food"),
    ("고양이", "goyangi", "cat", "animals"),
    ("개", "gae", "dog", "animals"),
    ("오늘", "oneul", "today", "time"),
    ("내일", "naeil", "tomorrow", "time"),
    ("어제", "eoje", "yesterday", "time"),
    ("하나", "hana", "one (native number)", "numbers"),
    ("둘", "dul", "two (native number)", "numbers"),
    ("셋", "set", "three (native number)", "numbers"),
    ("넷", "net", "four (native number)", "numbers"),
    ("다섯", "daseot", "five (native number)", "numbers"),
]

FINALS = [("한", "han"), ("국", "guk"), ("말", "mal"), ("밥", "bap"), ("물", "mul"),
          ("산", "san"), ("강", "gang"), ("집", "jip"), ("책", "chaek"), ("김", "gim"),
          ("문", "mun"), ("길", "gil")]

FACTS = [
    ("created", "Hangul was created in 1443 under King Sejong the Great and published in 1446 in a document called the Hunminjeongeum."),
    ("blocks", "Hangul letters are written in syllable blocks: a first consonant, a vowel, and sometimes a final consonant called batchim."),
    ("ieung", "ㅇ is silent when it starts a syllable, so 아 is just \"a\". At the end of a syllable it sounds like \"ng\", as in 강 (gang)."),
    ("shapes", "Several consonants are drawn after the shape of the mouth or tongue when saying them; ㄱ shows the back of the tongue touching the roof of the mouth."),
    ("hangul-day", "South Korea celebrates Hangul Day on October 9, and North Korea marks Chosŏn'gŭl Day on January 15."),
]

def main(out):
    notes = []
    def add(kind, fields, diff=None):
        n = {"kind": "hangul/" + kind, "fields": fields}
        if diff is not None:
            n["difficulty"] = round(diff, 2)
        notes.append(n)
    for letter, key, name, sound in CONS:
        add("jamo", {"key": key, "letter": letter, "name": name, "sound": sound, "group": "consonants"}, -0.5)
    for letter, key, name, sound in DOUBLE:
        add("jamo", {"key": key, "letter": letter, "name": name, "sound": sound, "group": "double-consonants"}, 0.5)
    for letter, rr in VOWELS:
        add("jamo", {"key": "v-" + rr, "letter": letter, "name": rr, "sound": rr, "group": "vowels"}, -0.5)
    for letter, rr in COMPOUND:
        add("jamo", {"key": "v-" + rr, "letter": letter, "name": rr, "sound": rr, "group": "compound-vowels"}, 0.6)
    for c, _, _, _ in CONS:
        for v, vr in VOWELS:
            syl = compose(c, v)
            rr = INIT_RR[c] + vr
            add("syllable", {"key": "s-" + format(ord(syl), "x"), "syllable": syl, "roman": rr, "group": "open"}, -0.2)
    for syl, rr in FINALS:
        add("syllable", {"key": "s-" + format(ord(syl), "x"), "syllable": syl, "roman": rr, "group": "batchim"}, 0.4)
    for hg, rr, en, topic in WORDS:
        add("word", {"key": "w-" + rr, "word": hg, "roman": rr, "meaning": en, "topic": topic}, 0.3)
    add("sequence", {"key": "o-consonants-1", "title": "Put these consonants in dictionary order", "items": [c[0] for c in CONS[:7]], "group": "hangul.consonants"})
    add("sequence", {"key": "o-consonants-2", "title": "Put these consonants in dictionary order", "items": [c[0] for c in CONS[7:]], "group": "hangul.consonants"})
    add("sequence", {"key": "o-vowels", "title": "Put these vowels in dictionary order", "items": [v[0] for v in VOWELS], "group": "hangul.vowels"})
    add("sequence", {"key": "o-numbers", "title": "Put the native numbers in order, one to five", "items": [w[0] for w in WORDS if w[3] == "numbers"], "group": "words.numbers"})
    for key, text in FACTS:
        add("fact", {"key": "f-" + key, "text": text})
    add("link", {"key": "l-wikipedia", "title": "Hangul on Wikipedia", "url": "https://en.wikipedia.org/wiki/Hangul",
                 "why": "How the alphabet was designed, and why its letter shapes look the way they do."})
    with open(os.path.join(out, "notes.jsonl"), "w", encoding="utf-8") as f:
        for n in notes:
            f.write(json.dumps(n, ensure_ascii=False) + "\n")
    print(len(notes), "notes")

if __name__ == "__main__":
    main(sys.argv[1])
