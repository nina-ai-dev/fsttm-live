"""gen_word.py: an interrupter's clips ("stop", "wait") from Paradee's voices, as gen_clips.py makes the wake word's:
the same voices, speeds, pitch, trimming and levels; the word said as a person says it over a voice (short, alone, or
in a short phrase), and near words and phrases as the negatives. Words that hold it ("stopped", "waiting") are in
neither set (a person may mean them so).

  python gen_word.py WORD OUT_DIR [N_TRAIN 8000] [N_TEST 1000]
"""
import os, sys
import numpy as np
sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))  # gen_clips.py beside it
import gen_clips as g

POS = {
    "stop": [(8, "Stop."), (6, "Stop!"), (2, "Stop?"), (3, "Stop it."), (2, "Stop, please."), (2, "Please stop."),
             (2, "Okay, stop."), (2, "Stop, stop."), (2, "Nina, stop."), (1, "No, stop."), (1, "Hey, stop!"),
             (1, "Stop there."), (1, "Stop talking.")],
    "wait": [(8, "Wait."), (6, "Wait!"), (2, "Wait?"), (3, "Wait a second."), (2, "Wait, wait."), (2, "Wait, please."),
             (2, "Nina, wait."), (2, "Hold on, wait."), (1, "No, wait."), (1, "Hey, wait!"), (1, "Wait a moment."),
             (1, "Okay, wait.")],
}
NEAR = {
    "stop": ["top", "shop", "stock", "stuff", "step", "stomp", "spot", "story", "start", "star", "Scott", "stab",
             "stuck", "strap", "sop", "slop", "drop", "stoop", "a top hat", "the top", "a shop", "on top", "stopwatch",
             "Tom", "pop", "hop", "chop", "mop", "stoke", "stone", "stove", "stub", "stamp", "Stoppard", "top it",
             "shop it", "step up", "start it", "stay", "Stan", "a stock", "spot on", "storm", "stall", "Paul"],
    "wait": ["weight", "white", "way", "wade", "what", "late", "gate", "eight", "wake", "waste", "waiter", "wet",
             "west", "rate", "bait", "Kate", "Nate", "weighed", "Dwight", "wait list", "away", "wave", "wane", "Wales",
             "great", "straight", "wit", "quite", "weigh it", "white light", "way out", "what a", "eight a.m.", "a weight",
             "Wayne", "wage", "wafer", "Waco", "weekend", "water", "wide", "write"],
}
# what the person and her echo say around it: plain speech that holds neither word (her narration, the radio)
SPEECH = ["The moon is reaching perigee today, its closest point to Earth.", "Golden leaves fall on the cobbled street.",
          "Knead the dough until it is smooth and elastic.", "Jupiter is the largest planet in our solar system.",
          "What time is it?", "Tell me about the weather tomorrow.", "Turn on the lights in the kitchen.",
          "I think we should go to the market later.", "That sounds lovely, thank you.", "Play some music, please.",
          "The village square is quiet in the morning.", "How are you today?", "Yes, that's right.", "No, thank you.",
          "Okay.", "Hmm, let me think.", "Nina.", "Hey Nina.", "Good morning.", "Can you hear me?"]

if __name__ == "__main__":
    word, out = sys.argv[1], sys.argv[2]
    n_train = int(sys.argv[3]) if len(sys.argv) > 3 else 8000
    n_test = int(sys.argv[4]) if len(sys.argv) > 4 else 1000
    rng = np.random.default_rng(1219)
    from openwakeword.data import generate_adversarial_texts
    adv = generate_adversarial_texts(input_text=word, N=1500, include_partial_phrase=1.0, include_input_words=0.0)
    adv = [a for a in adv if word not in a.lower()]
    negative = [(3, w) for w in NEAR[word]] + [(2, s) for s in SPEECH] + [(1, a) for a in sorted(set(adv))]
    g.fill(os.path.join(out, "positive_train"), POS[word], n_train, rng)
    g.fill(os.path.join(out, "positive_test"), POS[word], n_test, rng)
    g.fill(os.path.join(out, "negative_train"), negative, n_train, rng)
    g.fill(os.path.join(out, "negative_test"), negative, n_test, rng)
