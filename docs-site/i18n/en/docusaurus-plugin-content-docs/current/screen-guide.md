---

title: Reading the Screen
sidebar_position: 4
description: What the seats, colors, ranks, timer, and numbers on the livestream screen mean, with pictures.
---

This page is for people watching the stream for the first time. It explains the marks and numbers on the screen. For how to write each command, see [Essential Commands](./essential.md).

The screen has three main areas.

![The whole stream screen. 1 is the room and seats on the left, 2 is the clock, timer, and menu on the right, 3 is the head count, room, and work trends at the bottom.](/img/screen-guide-overview.webp)

1. **Room and seats** (the left side)
2. **Right side** (clock, timer, how to join, menu)
3. **Bottom** (head count, rooms, work trends)

:::info
The names and work names in the pictures are made-up samples. The on-screen text is in Japanese in these pictures, but the live screen also appears in English, Korean, and Traditional Chinese.
:::

## Reading a seat {#seats}

### An empty seat shows the command to sit there {#vacant}

An empty seat shows the command you type to sit there.

-   A seat that starts with `!`, such as `!54`, is a **regular seat**. Write `!54` in the chat to sit there.
-   A seat that starts with `/`, such as `/2`, is a **members-only seat**. Write `/2` in the chat to sit there. Only [YouTube members](https://www.youtube.com/channel/UCXuD2XmPTdpVy7zmwbFVZWg/join) can sit there.

Seat numbers continue across rooms. You can sit at a seat in a room that is not on screen right now, as long as you write its number. See [Essential Commands](./essential.md#in) for how to write it.

### What is on a seat {#seat-card}

![Sample regular seats. 1 is the empty seat "!54", 2 is the color of the seat number tab and top line, 3 is a seat on break, 4 is the icon of an ordered item.](/img/screen-guide-seats-general.webp)

1. An empty seat. It shows the command to sit there.
2. The number at the top left is the seat number. The color of this tab and the top line shows that person's total work time (see [Colors](#colors)).
3. A seat on break turns light green and shows a leaf mark and "Break" ([`!break`](./advanced.md#break)).
4. The icon next to the name is the item they ordered ([`!order`](./basic.md#order)).

The large text is the work name and the small text is the name. A seat without a work name shows the name in large text.

### Colors {#colors}

The color of the seat number tab and the top line comes from the total time that person has worked. Compare it with "Total work time colors" on the right side to get a rough idea of the hours.

-   White means 0 to 5 hours.
-   As the time grows, the color changes through light pink, orange, yellow, green, light blue, blue, and purple.
-   The pink at the far right means 1000 hours or more.

Time in break mode is not added to your total work time. Once you reach 1000 hours, you can choose your own color with [favorite color](./advanced.md#my).

### Rank and stars {#rank}

![Sample regular seats. 1 is the rank "R7", 2 is the total-work-time stars "★×20".](/img/screen-guide-seats-badges.webp)

1. A mark with a crown, such as `R7`, is a **rank**. It appears only for people who turned rank display mode on. Ranks go from R1 to R10 and rise as rank points increase. Turn it on or off with [`!rank`](./advanced.md#rank), and check your points with `!info d`.
2. `★×20` is the number of stars, one for every 1000 hours of total work time. `★×20` means 20,000 hours or more. It appears for people with 1000 or more total hours who are not showing a rank.

### Remaining time on members-only seats {#member-seats}

![A sample members-only seat. 1 is the empty seat "/2", 2 is the rank, 3 is the time left until automatic exit, "5h 56m left", 4 is the time since sitting down, "2h 4m".](/img/screen-guide-seats-member.webp)

1. A number that starts with `/` is the command for an empty seat.
2. Rank and stars are read the same way as on regular seats.
3. "5h 56m left" means **5 hours 56 minutes until automatic exit**.
4. "2h 4m" on the left is the time since sitting down. The bar shows how much of the planned time has already passed.

The round picture at the left of a seat is the profile picture.

Automatic exit is there to prevent forgetting to leave. You set the time when you enter. If you do not, it is 120 minutes (or your favorite work time, if you have set one). Extend it with [`!more`](./basic.md#more), and check your own remaining time with [`!seat`](./basic.md#seat). The remaining time appears only on members-only seats.

## Rooms switch automatically {#rooms}

The screen moves from room to room by itself. A room with people stays for about 8 seconds, and an empty room for about 5 seconds.

![The left half of the bottom area. 1 is "7 working", 2 is the dots showing which room is on screen and "Room 3".](/img/screen-guide-bottom-people.webp)

1. The number of people sitting at a seat right now.
2. The dots are the rooms. The long dot is the room on screen now. The dots after a small gap are the members-only rooms. For a members-only room, "Members only" appears under the room name.

The number of rooms goes up and down depending on how busy it is.

## Right side {#sidebar}

![The right side of the screen. 1 is the date and clock, 2 is the work and break timer, 3 is how to join, 4 is the menu, 5 is the total work time colors, 6 is the name of the song playing.](/img/screen-guide-sidebar.webp)

1. The **date and clock**.
2. The **timer**. It tells everyone on the stream when to work and when to rest, taking turns. The basic pattern is 25 minutes of work and 5 minutes of break, with a longer break a few times a day. A chime plays when it switches (once when work starts, twice when a break starts). It is not related to break mode or your total work time.
3. **Join via Chat**. Write `!in your task` in the chat to enter, and `!out` to leave. See [Essential Commands](./essential.md#in) for details.
4. The **menu**. These are pretend orders and they are free. Write a number, such as `!order 1`, and the item appears at your seat. The items change every few seconds. See [`!order`](./basic.md#order) for details.
5. **Total work time colors**. A guide to the seat colors. The numbers are hours.
6. The **song playing now**, with the artist.

## Bottom {#bottom}

As seen in [Rooms switch automatically](#rooms), the left half of the bottom area shows the head count and the rooms. The right half shows work trends.

![The right half of the bottom area. 3 is work trends, showing a genre name, its head count, and examples of work names.](/img/screen-guide-bottom-trend.webp)

### "N working" is not the number of YouTube viewers {#people}

"N working" is **the number of people sitting at a seat right now**. People on break are counted. It is the total of regular seats and members-only seats.

It does not match YouTube's concurrent viewers for these reasons.

-   People who are only watching and have not taken a seat are not counted.
-   Someone who closes the screen while still seated stays in the count until they use `!out` or are exited automatically.

### Work trends {#trend}

Work trends group the work names of the people sitting now by field, using AI. It shows up to 5 top fields, one at a time, about every 10 seconds. A line such as "Language 3 people" means three people are working on that field. The rounded boxes below are examples of work names.

It updates about every 15 minutes, so something you just entered may not be reflected yet. Work names appear on a screen anyone can see and are also used for work trends. Please do not use inappropriate words. To set a work name, see [Essential Commands](./essential.md#work-option).
