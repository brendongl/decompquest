/* Original test program written for DecompQuest. It is not from any game. */
int add_points(int score, int points) {
    int total = score + points * 3;
    if (total > 9999) {
        total = 9999;
    }
    return total;
}

int best_of(const int *scores, int count) {
    int best = 0;
    int i;
    for (i = 0; i < count; i++) {
        if (scores[i] > best) {
            best = scores[i];
        }
    }
    return best;
}
