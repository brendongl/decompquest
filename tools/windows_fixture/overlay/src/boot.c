/* Original test program written for DecompQuest. It is not from any game. */
extern int add_points(int score, int points);
extern int best_of(const int *scores, int count);

int round_scores[4] = { 120, 450, 90, 300 };

int __start(void) {
    int total = add_points(round_scores[0], round_scores[1]);
    return total + best_of(round_scores, 4);
}

unsigned int shuffle_seed(unsigned int seed) {
    seed ^= seed << 13;
    seed ^= seed >> 17;
    seed ^= seed << 5;
    return seed;
}

int count_letters(const char *text, char letter) {
    int found = 0;
    while (*text != '\0') {
        if (*text == letter) {
            found++;
        }
        text++;
    }
    return found;
}

void sort_scores(int *scores, int count) {
    int i;
    int j;
    for (i = 1; i < count; i++) {
        int held = scores[i];
        for (j = i - 1; j >= 0 && scores[j] < held; j--) {
            scores[j + 1] = scores[j];
        }
        scores[j + 1] = held;
    }
}

int days_in_month(int month, int year) {
    if (month == 2) {
        if (year % 400 == 0 || (year % 4 == 0 && year % 100 != 0)) {
            return 29;
        }
        return 28;
    }
    if (month == 4 || month == 6 || month == 9 || month == 11) {
        return 30;
    }
    return 31;
}
