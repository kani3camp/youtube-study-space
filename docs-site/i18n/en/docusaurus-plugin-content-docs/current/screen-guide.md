---

title: Reading the Screen
sidebar_position: 4
description: What the seats, colors, ranks, timer, and numbers on the livestream screen mean, with pictures.
---

This page is for people watching the stream for the first time. It explains the marks and numbers on the screen. For how to type each command, see [Essential Commands](./essential.md).

The screen has three main areas.

![The whole stream screen, divided into three areas by pink frames and numbers. 1 is the room and seats on the left, 2 is the clock, timer, and menu on the right, 3 is the number of people working, the rooms, and work trends at the bottom.](/img/screen-guide-overview.webp)

1. **Room and seats** (the left side)
2. **Right side** (clock, timer, how to join, menu)
3. **Bottom** (number of people working, rooms, work trends)

:::info
The names and work names in the pictures are made-up samples. The on-screen text in the pictures is in Japanese. Where this page quotes a piece of that text in English, the Japanese original is shown next to it.
:::

## Reading a seat {#seats}

### An empty seat shows the command to sit there {#vacant}

An empty seat shows the command you type to sit there.

-   A seat that starts with `!`, such as `!54`, is a **regular seat**. Type `!54` in the chat to sit there.
-   A seat that starts with `/`, such as `/2`, is a **members-only seat**. Type `/2` in the chat to sit there. Only [YouTube members](https://www.youtube.com/channel/UCXuD2XmPTdpVy7zmwbFVZWg/join) can sit there.

Seat numbers continue across rooms. You can sit at a seat in a room that is not on screen right now by typing `!number` or `/number`. See [Essential Commands](./essential.md#in) for how to type it.

### What is on a seat {#seat-card}

![Sample regular seats. 1 is the empty seat "!54", 2 is the color of the seat number tab and top line, 3 is a seat on break, 4 is the icon of an ordered item.](/img/screen-guide-seats-general.webp)

1. An empty seat. It shows the command to sit there.
2. The number at the top left is the seat number. The color of this tab and the top line shows that person's total work time (see [Colors](#colors)).
3. A seat on break (someone in break mode, which you start with [`!break`](./advanced.md#break)) turns light green and shows a leaf mark. On a regular seat that is not showing a rank or ★, and on a members-only seat, the word for "Break" (休憩中) is shown too.
4. The icon next to the name is the item they ordered ([`!order`](./basic.md#order)).

The large text is the work name and the small text is the user's name. A seat without a work name shows the user's name in large text.

### Colors {#colors}

The color of the seat number tab and the top line comes from the total time that person has worked. Compare it with "Total work time colors" (累計作業時間の色) on the right side to get a rough idea of the hours.

-   White means less than 5 hours.
-   As the time grows, the color changes through light pink, orange, yellow, green, light blue, blue, and purple.
-   The pink at the far right means 1000 hours or more.

Time in break mode is not added to your total work time. Once you reach 1000 hours, you can choose your own color with [favorite color](./advanced.md#my).

### Rank and stars {#rank}

![Sample regular seats. 1 is the rank "R7", 2 is the total-work-time stars "★×20".](/img/screen-guide-seats-badges.webp)

1. A mark with a crown, such as `R7`, is a **rank**. It appears only for people who turned rank display mode on. Ranks go from R1 to R10 and rise as rank points increase. Turn it on or off with [`!rank`](./advanced.md#rank), and check your points with [`!info d`](./basic.md#detailed-option-d).
2. `★×20` is the number of stars, one for every 1000 hours of total work time. `★×20` means 20,000 hours or more. It appears for people with 1000 or more total hours who are not showing a rank.

### Remaining time on members-only seats {#member-seats}

![Sample members-only seats. 1 is the time since sitting down, "2h 4m", 2 is the time left until automatic exit, "あと5h 56m" (5h 56m left), 3 is the empty seat "/2".](/img/screen-guide-seats-member.webp)

1. "2h 4m" is the time since sitting down. The bar above it shows how much of the planned time has already passed.
2. "あと5h 56m" (5h 56m left) means **5 hours 56 minutes until automatic exit**.
3. A number that starts with `/` is the command for an empty seat.

The round picture at the left of a seat is the profile picture. Rank and stars are read the same way as on regular seats.

Automatic exit keeps people from staying seated after they forget to leave. You set the time when you enter, with the [`min` option](./essential.md#min-option). If you do not, it is your favorite work time (if you have set one) or a preset time. Extend it with [`!more`](./basic.md#more), and check your own remaining time with [`!seat`](./basic.md#seat). The remaining time appears only on members-only seats.

## Rooms switch automatically {#rooms}

The screen moves from room to room by itself. A room with people stays for about 8 seconds, and an empty room for about 5 seconds.

![The left half of the bottom area. 1 is "12人が作業中" (12 working), 2 is the dots showing which room is on screen and "ルーム3" (Room 3).](/img/screen-guide-bottom-people.webp)

1. The number of people sitting at a seat right now.
2. The dots are the rooms. The long dot is the room on screen now. The dots after a small gap are the members-only rooms. For a members-only room, "Members only" (メンバー限定) appears under the room name.

The number of rooms can go up and down depending on how busy it is.

## Right side {#sidebar}

![The top half of the right side of the screen. 1 is the date and clock, 2 is the work and break timer, 3 is how to join.](/img/screen-guide-sidebar-top.webp)

1. The **date and clock**.
2. The **timer**. It alternates between work and break periods for everyone on the stream. The basic pattern is 25 minutes of work and 5 minutes of break, with a longer break a few times a day. A chime plays when it switches (once when work starts, twice when a break starts). Even when the timer shows a break, you are not put into break mode automatically, and your total work time is not affected.
3. **Join via Chat**. Type `!in your task` in the chat to enter, and `!out` to leave. See [Essential Commands](./essential.md#in) for details.

![The bottom half of the right side of the screen. 4 is the menu, 5 is the total work time colors, 6 is the name of the song playing.](/img/screen-guide-sidebar-bottom.webp)

4. The **menu**. Just for fun, no charge. Type a number, such as `!order 1`, and the item appears at your seat. The items change every few seconds. See [`!order`](./basic.md#order) for details.
5. **Total work time colors**. A guide to the seat colors. The numbers are hours.
6. The **song playing now**, with the artist name.

## Bottom {#bottom}

As seen in [Rooms switch automatically](#rooms), the left half of the bottom area shows the number of people working and the rooms. The right half shows work trends.

### "N working" is not the number of YouTube viewers {#people}

"N working" (◯人が作業中) is **the number of people sitting at a seat right now**. People on break are counted. It is the total across all rooms, regular and members-only, not just the room on screen.

It does not match YouTube's concurrent viewers for these reasons.

-   People who are only watching and have not taken a seat are not counted.
-   Someone who closes the stream while still seated stays in the count until they use `!out` or are exited automatically.

### Work trends {#trend}

![The right half of the bottom area. Work trends shows a field name and its number of people, and examples of work names.](/img/screen-guide-bottom-trend.webp)

"Work trends" groups the work names of the people sitting now by field, using AI. It shows up to 5 top fields, one at a time, about every 10 seconds. A line such as "語学 4人" (Language, 4 people) means four people are working in that field. The rounded boxes below are examples of work names.

It updates about every 15 minutes, so something you just entered may not be reflected yet. Work names appear on a screen anyone can see and are also used for work trends. Please do not use inappropriate words. To set a work name, see [Essential Commands](./essential.md#work-option).
