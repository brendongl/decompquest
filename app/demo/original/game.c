/* Kettle Hop: the demo game's original code. Our own game, written for DecompQuest.
   tools/demo builds original.hex from this file. The app does not include this file. */

int roof_height(int x) {
    int house = x / 5;
    int h = 30 + house * 7 % 4 * 8;
    if (house % 3 == 1) h = h + 10;
    return h;
}

int hero_frame(int time) {
    if (!on_roof) return 3;
    return time / 8 % 3;
}

void walk_on(void) {
    scroll = scroll + 1;
    if (streak > 4) scroll = scroll + 1;
}

void fall_and_land(void) {
    speed = speed + 3;
    hero_y = hero_y - speed / 16;
    on_roof = 0;
    if (hero_y <= ground) {
        hero_y = ground;
        speed = 0;
        on_roof = 1;
    }
}

void hop(void) {
    if (button && on_roof) {
        speed = -58;
        on_roof = 0;
        steam = 24;
    }
    if (!button && speed < -30) speed = -30;
}

int steam_size(int age) {
    int size = 2 + age / 4;
    if (age > 16) size = 24 - age;
    return size;
}

int sky_color(int row) {
    int red = 1 + row;
    int green = 1 + row / 5;
    int blue = 4 + row / 3;
    return red * 256 + green * 16 + blue;
}

int star_at(int x, int y) {
    int n = x * 37 + y * 91;
    n = n ^ (n >> 3);
    return n % 29 == 0;
}

int chimney_at(int x) {
    if (x < 14) return 0;
    if (x % 5 != 2) return 0;
    return x * 3 % 7 < 4 ? 14 : 0;
}

int sugar_at(int x) {
    int spot = x % 10;
    if (x < 12 || spot > 4) return 0;
    return 26 + spot * (4 - spot) * 5;
}

int touching(int dx, int dy) {
    if (dx < 0) dx = -dx;
    if (dy < 0) dy = -dy;
    return dx < 13 && dy < 15;
}

void add_score(void) {
    streak = streak + 1;
    score = score + 10;
    if (streak % 5 == 0) score = score + 50;
}

int window_lit(int x, int floor, int time) {
    int n = x * 13 + floor * 7;
    if (n % 4 == 0) return 0;
    return (n + time / 90) % 5 != 0;
}

int paint(int part) {
    if (part == 0) return 0xE84;
    if (part == 1) return 0xFC8;
    if (part == 2) return 0xA42;
    if (part == 3) return 0x436;
    if (part == 4) return 0x96A;
    if (part == 5) return 0x214;
    if (part == 6) return 0xFC5;
    if (part == 7) return 0xC57;
    return 0xFFE;
}
