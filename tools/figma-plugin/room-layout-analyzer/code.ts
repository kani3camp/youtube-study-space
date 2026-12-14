const POSITION_DECIMAL_PLACES = 10;

figma.showUI(__html__, { width: 400, height: 300 });

figma.ui.onmessage = async (msg) => {
  if (msg.type === 'getFrames') {
    try {
      const frameList = getFramesInCurrentPage();
      figma.ui.postMessage({ type: 'frameList', frames: frameList });
    } catch (err) {
      const message = err instanceof Error ? err.message : String(err);
      figma.notify(message, { error: true });
      figma.ui.postMessage({ type: 'error', message });
    }
  }
};

type RoomLayoutFrame = {
  frameName: string,
  layoutStr: string,
}

function getFramesInCurrentPage(): RoomLayoutFrame[] {
  const frames = figma.currentPage.findAll((node) => node.type === "FRAME") as Array<FrameNode>;
  const layoutFrames: RoomLayoutFrame[] = [];
  
  type Seat = ComponentNode | InstanceNode;
  type ParsedSeat = {
    seat: Seat,
    seatId: number,
    seatNumberText: string,
  };

  function getSeatNumberText(frame: FrameNode, seatGroup: Seat): string {
    const textNode = seatGroup.findChild((node) => node.type === "TEXT");
    if (!textNode || textNode.type !== "TEXT") {
      throw new Error(`フレーム "${frame.name}" の Seat "${seatGroup.name}" に座席番号のTEXTノードが見つかりません`);
    }
    return (textNode as TextNode).characters;
  }
  
  for (const frame of frames) {
    console.log('\n' + frame.name);
    
    const seatGroups = frame.findAll((node) => (node.type === "COMPONENT" || node.type === "INSTANCE") && node.name === "Seat") as Array<Seat>;
    // 座席番号は1回だけ読み取って検証し、以降のソート・重複チェック・出力では検証済みの seatId を使う。
    const parsedSeats: ParsedSeat[] = seatGroups.map((seat) => {
      const seatNumberText = getSeatNumberText(frame, seat);
      return { seat, seatId: parseSeatId(seatNumberText, frame.name), seatNumberText };
    });

    // 座席番号の重複チェック（"1" と "01" のように表記が違っても同じ番号なら重複とみなす）
    const seatNumberTextById = new Map<number, string>();
    for (const { seatId, seatNumberText } of parsedSeats) {
      const existingText = seatNumberTextById.get(seatId);
      if (existingText !== undefined) {
        throw new Error(`フレーム "${frame.name}" で座席番号 ${seatId} が重複しています（"${existingText}" と "${seatNumberText}"）`);
      }
      seatNumberTextById.set(seatId, seatNumberText);
    }

    parsedSeats.sort((a, b) => a.seatId - b.seatId);
    for (const { seat, seatId } of parsedSeats) {
      console.log(`${seatId} ${roundToDecimalPlace(seat.x, POSITION_DECIMAL_PLACES)} ${roundToDecimalPlace(seat.y, POSITION_DECIMAL_PLACES)}`);
    }
    
    layoutFrames.push({
      frameName: frame.name,
      layoutStr: parsedSeats.map(({ seat, seatId }) => {
        const seatStr = `{id: ${seatId}, x: ${roundToDecimalPlace(seat.x, POSITION_DECIMAL_PLACES)}, y: ${roundToDecimalPlace(seat.y, POSITION_DECIMAL_PLACES)}, rotate: 0,},`
        return seatStr;
      }).join('\n'),
    })
  }

  return layoutFrames;
}

/**
 * 座席番号のテキストを検証済みの座席IDに変換する。
 *
 * 前後の空白は無視し、ASCII数字のみからなる1以上の安全な整数だけを受け付ける。
 * 出力はルーム定義の `id: number` にそのまま埋め込まれるため、数値として解釈できない値はエラーにする。
 * 実在する座席番号は1以上で、座席ID 0 は bot の `!in 0` で「番号が最小の空席を自動で選ぶ」指定に使われるため、座席番号としては使えない。
 *
 * @param seatNumberText - 座席番号のTEXTノードの文字列。
 * @param frameName - エラーメッセージで対象を特定するためのフレーム名。
 * @returns 検証済みの座席ID。
 */
function parseSeatId(seatNumberText: string, frameName: string): number {
  const normalized = seatNumberText.trim();
  const seatId = Number(normalized);
  if (!/^[0-9]+$/.test(normalized) || !Number.isSafeInteger(seatId) || seatId < 1) {
    throw new Error(`フレーム "${frameName}" の座席番号 "${seatNumberText}" は1以上の整数ではありません`);
  }
  return seatId;
}

/**
 * Rounds a number to the specified number of decimal places.
 *
 * @param value - The number to be rounded.
 * @param decimalPlaces - The number of decimal places to round to.
 * @returns The rounded number.
 */
function roundToDecimalPlace(value: number, decimalPlaces: number): number {
  const factor = Math.pow(10, decimalPlaces);
  return Math.round(value * factor) / factor;
}
