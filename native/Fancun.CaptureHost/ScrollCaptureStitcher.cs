namespace Fancun.CaptureHost;

internal enum ScrollAppendStatus
{
    FirstFrame,
    Stitched,
    Static,
    Overshoot,
    MaxHeightReached
}

internal readonly record struct ScrollAppendResult(
    ScrollAppendStatus Status,
    int DeltaY,
    int TotalHeight,
    int FrameCount,
    double MatchError);

/// <summary>
/// Pure vertical image stitcher and adaptive scroll policy for universal scrolling screenshots.
/// Operates directly on top-down BGRA32 region buffers (zero WPF dependencies, fully testable).
///
/// Alignment combines two complementary matchers so it works accurately across ALL apps:
/// 1. Moving-foreground Edge Dice matcher (exact on fixed-wallpaper / parallax / Acrylic apps like Telegram,
///    where 60%+ of the viewport is stationary background doodle art and floating date pills sit near the top).
/// 2. Direct full-overlap RGB matcher fallback (covers edge-less smooth gradients / photos).
/// </summary>
internal sealed class ScrollCaptureStitcher
{
    // ponytail: 32,000px / 240 steps cap keeps memory bounded (~150MB worst-case) on infinite-scroll feeds; make configurable if needed.
    public const int MaxStitchedHeight = 32000;
    public const int MaxScrollSteps = 240;
    public const int DefaultWheelDelta = -360;
    public const int MinWheelDelta = -40;
    public const int MaxWheelDelta = -1200;

    private const int GridCols = 96;
    private const double StaticMeanChannelThreshold = 1.5;
    private const double StaticChangedPixelRatioMax = 0.008;
    private const int StaticPixelChannelDiffThreshold = 12;
    private const double RowChangedMeanThreshold = 2.6;
    private const double DirectMatchMeanMax = 5.5;
    private const double DirectMatchInlierMin = 0.88;
    private const double DirectMatchInlierRowMax = 8.5;
    private const int MovingPixelThreshold = 10;
    private const int MovingEdgeThreshold = 18;
    private const double EdgeDiceMinScore = 0.30;
    private const double EdgeDiceMinRatioOverSecond = 1.40;

    private readonly int _width;
    private readonly int _height;
    private readonly int _stride;
    private readonly int _matchX0;
    private readonly int _matchX1;
    private readonly int[] _gridXs;
    private readonly List<byte[]> _stitchedChunks = new(32);

    private byte[]? _prevFrame;
    private byte[]? _prevGridRgb;
    private byte[]? _prevGridEdge;
    private byte[]? _pendingFooter;
    private int _pendingFooterHeight;
    private int _stitchedHeight;
    private int _frameCount;
    private int _stableBottomStatic;

    public ScrollCaptureStitcher(int width, int height)
    {
        if (width < 8 || height < 8)
        {
            throw new ArgumentOutOfRangeException(nameof(width), "滚动截图区域过小");
        }
        _width = width;
        _height = height;
        _stride = width * 4;

        // Exclude left micro-margin and right vertical scrollbar column from overlap matching.
        var leftSkip = Math.Min(8, width / 20);
        var rightSkip = Math.Min(24, Math.Max(8, width / 10));
        if (width - leftSkip - rightSkip < 16)
        {
            leftSkip = 0;
            rightSkip = 0;
        }
        _matchX0 = leftSkip;
        _matchX1 = width - rightSkip;

        _gridXs = new int[GridCols];
        var span = Math.Max(1, _matchX1 - _matchX0 - 1);
        for (var c = 0; c < GridCols; c++)
        {
            _gridXs[c] = _matchX0 + (c * span) / (GridCols - 1);
        }
    }

    public int Width => _width;
    public int FrameHeight => _height;
    public int FrameCount => _frameCount;
    public int TotalHeight => _stitchedHeight + _pendingFooterHeight;

    public bool AreFramesStatic(byte[] a, byte[] b)
    {
        if (a.Length < _stride * _height || b.Length < _stride * _height)
        {
            return false;
        }
        var sampleStepX = Math.Max(1, (_matchX1 - _matchX0) / 96);
        var sampleStepY = Math.Max(1, _height / 160);
        long changedPixels = 0;
        long totalPixels = 0;
        long totalChannelDiff = 0;

        for (var y = 0; y < _height; y += sampleStepY)
        {
            var rowOff = y * _stride;
            for (var x = _matchX0; x < _matchX1; x += sampleStepX)
            {
                var p = rowOff + x * 4;
                var db = Math.Abs(a[p] - b[p]);
                var dg = Math.Abs(a[p + 1] - b[p + 1]);
                var dr = Math.Abs(a[p + 2] - b[p + 2]);
                totalChannelDiff += db + dg + dr;
                if (db >= StaticPixelChannelDiffThreshold || dg >= StaticPixelChannelDiffThreshold || dr >= StaticPixelChannelDiffThreshold)
                {
                    changedPixels++;
                }
                totalPixels++;
            }
        }

        if (totalPixels == 0)
        {
            return true;
        }
        var overallMean = (double)totalChannelDiff / (totalPixels * 3.0);
        var changedRatio = (double)changedPixels / totalPixels;
        return overallMean <= StaticMeanChannelThreshold && changedRatio <= StaticChangedPixelRatioMax;
    }

    public ScrollAppendResult TryAppendFrame(byte[] frameBgra, bool allowDisjointAppend = false)
    {
        var expectedBytes = _stride * _height;
        if (frameBgra.Length < expectedBytes)
        {
            throw new ArgumentException("Frame buffer smaller than expected region size.", nameof(frameBgra));
        }

        var copy = new byte[expectedBytes];
        Buffer.BlockCopy(frameBgra, 0, copy, 0, expectedBytes);
        BuildGridFeatures(copy, out var currGridRgb, out var currGridEdge);

        if (_prevFrame == null || _prevGridRgb == null || _prevGridEdge == null)
        {
            _stitchedChunks.Add(copy);
            _stitchedHeight = _height;
            _frameCount = 1;
            _prevFrame = copy;
            _prevGridRgb = currGridRgb;
            _prevGridEdge = currGridEdge;
            return new ScrollAppendResult(ScrollAppendStatus.FirstFrame, 0, TotalHeight, _frameCount, 0);
        }

        if (AreFramesStatic(_prevFrame, copy))
        {
            return new ScrollAppendResult(ScrollAppendStatus.Static, 0, TotalHeight, _frameCount, 0);
        }

        DetectStaticBands(_prevFrame, copy, out var topStatic, out var bottomStatic);

        // Hold a real sticky footer once so it never duplicates on every scrolled frame.
        if (_frameCount == 1 && bottomStatic > 0 && HasNonUniformContent(copy, _height - bottomStatic, bottomStatic))
        {
            TrimTailRows(bottomStatic);
            _pendingFooterHeight = bottomStatic;
            _pendingFooter = SliceRows(copy, _height - bottomStatic, bottomStatic);
            _stableBottomStatic = bottomStatic;
        }
        else if (_pendingFooterHeight > 0)
        {
            if (bottomStatic < _pendingFooterHeight)
            {
                var releaseRows = _pendingFooterHeight - bottomStatic;
                if (_pendingFooter != null && releaseRows > 0)
                {
                    var releaseChunk = new byte[releaseRows * _stride];
                    Buffer.BlockCopy(_pendingFooter, 0, releaseChunk, 0, releaseChunk.Length);
                    _stitchedChunks.Add(releaseChunk);
                    _stitchedHeight += releaseRows;
                }
                _pendingFooterHeight = bottomStatic;
                _pendingFooter = bottomStatic > 0 ? SliceRows(copy, _height - bottomStatic, bottomStatic) : null;
                _stableBottomStatic = bottomStatic;
            }
            else if (bottomStatic > 0)
            {
                _pendingFooter = SliceRows(copy, _height - _pendingFooterHeight, _pendingFooterHeight);
            }
        }

        var activeTop = topStatic;
        var activeBottom = _height - Math.Max(_pendingFooterHeight, _stableBottomStatic > 0 ? Math.Min(bottomStatic, _stableBottomStatic) : 0);
        if (activeBottom - activeTop < Math.Min(32, _height / 3))
        {
            activeTop = 0;
            activeBottom = _height - _pendingFooterHeight;
        }

        var match = EstimateScrollDelta(_prevFrame, _prevGridRgb, _prevGridEdge, copy, currGridRgb, currGridEdge, activeTop, activeBottom);
        if (!match.Found)
        {
            if (allowDisjointAppend)
            {
                var appendStart = activeTop;
                var appendCount = Math.Max(1, activeBottom - appendStart);
                return AppendNewRows(copy, currGridRgb, currGridEdge, appendStart, appendCount, 0);
            }
            return new ScrollAppendResult(ScrollAppendStatus.Overshoot, 0, TotalHeight, _frameCount, match.Error);
        }

        var delta = match.DeltaY;
        var srcStart = activeBottom - delta;
        if (srcStart < activeTop)
        {
            srcStart = activeTop;
            delta = activeBottom - srcStart;
        }
        if (delta <= 0)
        {
            return new ScrollAppendResult(ScrollAppendStatus.Static, 0, TotalHeight, _frameCount, match.Error);
        }

        return AppendNewRows(copy, currGridRgb, currGridEdge, srcStart, delta, match.Error);
    }

    private ScrollAppendResult AppendNewRows(byte[] copy, byte[] currGridRgb, byte[] currGridEdge, int srcStartRow, int rowCount, double error)
    {
        var remainingCapacity = MaxStitchedHeight - TotalHeight;
        if (remainingCapacity <= 0)
        {
            return new ScrollAppendResult(ScrollAppendStatus.MaxHeightReached, 0, TotalHeight, _frameCount, error);
        }

        var clampedRows = Math.Min(rowCount, remainingCapacity);
        if (clampedRows > 0)
        {
            _stitchedChunks.Add(SliceRows(copy, srcStartRow, clampedRows));
            _stitchedHeight += clampedRows;
        }
        _frameCount++;
        _prevFrame = copy;
        _prevGridRgb = currGridRgb;
        _prevGridEdge = currGridEdge;

        var status = TotalHeight >= MaxStitchedHeight ? ScrollAppendStatus.MaxHeightReached : ScrollAppendStatus.Stitched;
        return new ScrollAppendResult(status, clampedRows, TotalHeight, _frameCount, error);
    }

    public byte[] BuildFinalBgr24(out int width, out int height, out int stride)
    {
        width = _width;
        height = Math.Max(1, TotalHeight);
        stride = (width * 3 + 3) & ~3;
        var bgr24 = new byte[checked(stride * height)];

        var dstRow = 0;
        foreach (var chunk in _stitchedChunks)
        {
            var chunkRows = chunk.Length / _stride;
            CopyBgraChunkToBgr24(chunk, chunkRows, bgr24, ref dstRow, stride);
        }
        if (_pendingFooter != null && _pendingFooterHeight > 0)
        {
            CopyBgraChunkToBgr24(_pendingFooter, _pendingFooterHeight, bgr24, ref dstRow, stride);
        }

        return bgr24;
    }

    public static int InitialWheelDeltaForRegion(int regionHeight)
    {
        // Target 35%-50% viewport shift so overlap stays generous and top floating badges stay out of seams.
        if (regionHeight <= 260) return -120;
        if (regionHeight <= 520) return -240;
        if (regionHeight <= 900) return -360;
        return -480;
    }

    public static int RecommendNextWheelDelta(int currentWheelDelta, int measuredDeltaY, int activeViewportHeight)
    {
        var absWheel = Math.Abs(currentWheelDelta);
        if (absWheel == 0) absWheel = Math.Abs(DefaultWheelDelta);
        if (activeViewportHeight <= 32 || measuredDeltaY <= 0)
        {
            return -Math.Clamp(absWheel, Math.Abs(MinWheelDelta), Math.Abs(MaxWheelDelta));
        }

        var ratio = (double)measuredDeltaY / activeViewportHeight;
        if (ratio > 0.56)
        {
            // Keep scroll step under ~56% so top floating headers (like Telegram date pills) never enter seams.
            var target = (int)Math.Round(absWheel * (0.42 / ratio));
            return -Math.Clamp(Math.Min(target, absWheel - 20), Math.Abs(MinWheelDelta), Math.Abs(MaxWheelDelta));
        }
        if (ratio < 0.22)
        {
            var scale = Math.Min(1.8, 0.42 / Math.Max(0.06, ratio));
            var target = (int)Math.Round(absWheel * scale);
            return -Math.Clamp(Math.Max(target, absWheel + 60), Math.Abs(MinWheelDelta), Math.Abs(MaxWheelDelta));
        }
        return -Math.Clamp(absWheel, Math.Abs(MinWheelDelta), Math.Abs(MaxWheelDelta));
    }

    private void BuildGridFeatures(byte[] frame, out byte[] gridRgb, out byte[] gridEdge)
    {
        gridRgb = new byte[_height * GridCols * 3];
        var luma = new byte[_height * GridCols];
        gridEdge = new byte[_height * GridCols];

        for (var y = 0; y < _height; y++)
        {
            var rowBase = y * _stride;
            var lumaBase = y * GridCols;
            var rgbBase = lumaBase * 3;
            for (var c = 0; c < GridCols; c++)
            {
                var p = rowBase + _gridXs[c] * 4;
                var b = frame[p];
                var g = frame[p + 1];
                var r = frame[p + 2];
                gridRgb[rgbBase + c * 3] = b;
                gridRgb[rgbBase + c * 3 + 1] = g;
                gridRgb[rgbBase + c * 3 + 2] = r;
                luma[lumaBase + c] = (byte)((b + g * 2 + r) >> 2);
            }
        }

        for (var y = 1; y < _height; y++)
        {
            var rowOff = y * GridCols;
            var prevRowOff = (y - 1) * GridCols;
            for (var c = 1; c < GridCols; c++)
            {
                var cur = luma[rowOff + c];
                var e = Math.Abs(cur - luma[rowOff + c - 1]) + Math.Abs(cur - luma[prevRowOff + c]);
                gridEdge[rowOff + c] = (byte)Math.Min(255, e);
            }
        }
    }

    private (bool Found, int DeltaY, double Error) EstimateScrollDelta(
        byte[] prev,
        byte[] prevGridRgb,
        byte[] prevGridEdge,
        byte[] curr,
        byte[] currGridRgb,
        byte[] currGridEdge,
        int activeTop,
        int activeBottom)
    {
        var activeH = activeBottom - activeTop;
        if (activeH < 24)
        {
            return (false, 0, 255);
        }

        // 1) Try moving-foreground Edge Dice first: immune to fixed wallpapers (Telegram/Acrylic),
        //    floating top date pills, sticky bars, AND blank whitespace gaps — and exact on normal apps too!
        var candidates = FindMovingEdgeCandidates(prevGridRgb, prevGridEdge, currGridRgb, currGridEdge, activeTop, activeBottom);
        if (candidates.Count > 0)
        {
            var bestFound = false;
            var bestDelta = 0;
            var bestErr = double.MaxValue;
            var bestQuality = -1.0;

            foreach (var cand in candidates)
            {
                var (directOk, directErr, _) = VerifyFullOverlap(prev, curr, activeTop, activeBottom, cand.DeltaY);
                if (directOk)
                {
                    var quality = 2.0 + cand.Dice - directErr * 0.05;
                    if (!bestFound || quality > bestQuality)
                    {
                        bestFound = true;
                        bestDelta = cand.DeltaY;
                        bestErr = directErr;
                        bestQuality = quality;
                    }
                    continue;
                }

                // Fixed-wallpaper apps (Telegram/Acrylic): verify exact pixel match over moving foreground pixels only.
                var (fgOk, fgErr, fgRatio, fgMatched) = VerifyForegroundOverlap(prev, curr, activeTop, activeBottom, cand.DeltaY);
                if (fgOk)
                {
                    var quality = cand.Dice * 0.6 + fgRatio * 1.2 + Math.Min(0.4, fgMatched / 500.0) - fgErr * 0.04;
                    if (!bestFound || quality > bestQuality)
                    {
                        bestFound = true;
                        bestDelta = cand.DeltaY;
                        bestErr = fgErr;
                        bestQuality = quality;
                    }
                }
            }

            if (bestFound)
            {
                return (true, bestDelta, bestErr);
            }
        }

        // 2) Fallback: direct strip + full-overlap matcher (covers edge-less smooth gradients / photos).
        return EstimateShiftByDirectOverlap(prev, prevGridRgb, curr, currGridRgb, activeTop, activeBottom);
    }

    private List<(int DeltaY, double Dice)> FindMovingEdgeCandidates(
        byte[] prevRgb,
        byte[] prevEdge,
        byte[] currRgb,
        byte[] currEdge,
        int activeTop,
        int activeBottom)
    {
        var results = new List<(int DeltaY, double Dice)>(4);
        var activeH = activeBottom - activeTop;
        // Skip a small top floating-badge zone (e.g. Telegram sticky date pill) when viewport is tall enough.
        var matchTop = activeTop + (activeH >= 180 ? Math.Min(48, activeH / 8) : 0);
        var matchH = activeBottom - matchTop;
        var maxDelta = Math.Min(matchH - 16, (int)(activeH * 0.78));
        if (maxDelta < 4)
        {
            return results;
        }

        var prevFg = new byte[_height * GridCols];
        var currFg = new byte[_height * GridCols];
        var prevRowCounts = new int[_height];
        var currRowCounts = new int[_height];

        for (var y = matchTop; y < activeBottom; y++)
        {
            var rowOff = y * GridCols;
            var rgbOff = rowOff * 3;
            var pc = 0;
            var cc = 0;
            for (var c = 0; c < GridCols; c++)
            {
                var p = rgbOff + c * 3;
                var diff = Math.Max(
                    Math.Abs(prevRgb[p] - currRgb[p]),
                    Math.Max(Math.Abs(prevRgb[p + 1] - currRgb[p + 1]), Math.Abs(prevRgb[p + 2] - currRgb[p + 2])));
                if (diff <= MovingPixelThreshold)
                {
                    continue;
                }
                if (prevEdge[rowOff + c] >= MovingEdgeThreshold)
                {
                    prevFg[rowOff + c] = 1;
                    pc++;
                }
                if (currEdge[rowOff + c] >= MovingEdgeThreshold)
                {
                    currFg[rowOff + c] = 1;
                    cc++;
                }
            }
            prevRowCounts[y] = pc;
            currRowCounts[y] = cc;
        }

        var prevPrefix = new int[_height + 1];
        var currPrefix = new int[_height + 1];
        for (var y = 0; y < _height; y++)
        {
            prevPrefix[y + 1] = prevPrefix[y] + prevRowCounts[y];
            currPrefix[y + 1] = currPrefix[y] + currRowCounts[y];
        }

        var totalMovingEdges = (prevPrefix[activeBottom] - prevPrefix[matchTop]) + (currPrefix[activeBottom] - currPrefix[matchTop]);
        var minDenom = Math.Max(44, totalMovingEdges / 6);

        var coarseStep = maxDelta > 300 ? 2 : 1;
        const int topK = 8;
        Span<int> topDeltas = stackalloc int[topK];
        Span<double> topScores = stackalloc double[topK];
        for (var i = 0; i < topK; i++)
        {
            topDeltas[i] = -1;
            topScores[i] = -1;
        }

        for (var d = 2; d <= maxDelta; d += coarseStep)
        {
            var dice = ComputeMovingEdgeDice(prevRgb, prevFg, prevPrefix, currRgb, currFg, currPrefix, matchTop, activeBottom, d, minDenom);
            if (dice <= 0) continue;

            if (dice > topScores[topK - 1])
            {
                var pos = topK - 1;
                while (pos > 0 && dice > topScores[pos - 1])
                {
                    topScores[pos] = topScores[pos - 1];
                    topDeltas[pos] = topDeltas[pos - 1];
                    pos--;
                }
                topScores[pos] = dice;
                topDeltas[pos] = d;
            }
        }

        var evaluated = new HashSet<int>();
        var refined = new List<(double Dice, int Delta)>(topK * 5);
        for (var i = 0; i < topK; i++)
        {
            var center = topDeltas[i];
            if (center <= 0) continue;
            for (var offset = -2; offset <= 2; offset++)
            {
                var d = center + offset;
                if (d < 1 || d > maxDelta || !evaluated.Add(d)) continue;
                var dice = ComputeMovingEdgeDice(prevRgb, prevFg, prevPrefix, currRgb, currFg, currPrefix, matchTop, activeBottom, d, minDenom);
                if (dice > 0)
                {
                    refined.Add((dice, d));
                }
            }
        }

        if (refined.Count == 0)
        {
            return results;
        }

        refined.Sort((a, b) => b.Dice.CompareTo(a.Dice));
        var topDice = refined[0].Dice;
        if (topDice < EdgeDiceMinScore)
        {
            return results;
        }

        // Collect up to 4 distinct local peaks (spaced >5px apart) within reasonable distance of the best Dice score.
        foreach (var item in refined)
        {
            if (item.Dice < Math.Max(EdgeDiceMinScore, topDice * 0.55)) break;
            var nearExisting = false;
            for (var i = 0; i < results.Count; i++)
            {
                if (Math.Abs(results[i].DeltaY - item.Delta) <= 5)
                {
                    nearExisting = true;
                    break;
                }
            }
            if (!nearExisting)
            {
                results.Add((item.Delta, item.Dice));
                if (results.Count >= 4) break;
            }
        }

        // Guard against ambiguous repeating textures when only one low-confidence peak exists.
        if (results.Count >= 2 && topDice < 0.72)
        {
            var second = results[1].Dice;
            if (second > 0.001 && topDice / second < EdgeDiceMinRatioOverSecond && topDice < 0.45)
            {
                results.Clear();
            }
        }
        return results;
    }

    private static double ComputeMovingEdgeDice(
        byte[] prevRgb,
        byte[] prevFg,
        int[] prevPrefix,
        byte[] currRgb,
        byte[] currFg,
        int[] currPrefix,
        int matchTop,
        int activeBottom,
        int d,
        int minDenom)
    {
        var denom = (prevPrefix[activeBottom] - prevPrefix[matchTop + d]) + (currPrefix[activeBottom - d] - currPrefix[matchTop]);
        if (denom < minDenom)
        {
            return 0;
        }

        var hits = 0;
        var rowStep = (activeBottom - (matchTop + d)) > 420 ? 2 : 1;
        for (var y = matchTop + d; y < activeBottom; y += rowStep)
        {
            var pRow = y * GridCols;
            var cRow = (y - d) * GridCols;
            var pRgbRow = pRow * 3;
            var cRgbRow = cRow * 3;
            for (var c = 0; c < GridCols; c++)
            {
                if (prevFg[pRow + c] == 0 || currFg[cRow + c] == 0) continue;
                var pp = pRgbRow + c * 3;
                var cp = cRgbRow + c * 3;
                var err = Math.Abs(prevRgb[pp] - currRgb[cp])
                    + Math.Abs(prevRgb[pp + 1] - currRgb[cp + 1])
                    + Math.Abs(prevRgb[pp + 2] - currRgb[cp + 2]);
                if (err <= 36) // <= 12 per channel
                {
                    hits++;
                }
            }
        }
        return (2.0 * hits * rowStep) / denom;
    }

    private (bool Ok, double MeanError, double MatchRatio, int MatchedCount) VerifyForegroundOverlap(
        byte[] prev,
        byte[] curr,
        int activeTop,
        int activeBottom,
        int delta)
    {
        var matchTop = activeTop + (activeBottom - activeTop >= 180 ? Math.Min(48, (activeBottom - activeTop) / 8) : 0);
        var overlapRows = activeBottom - matchTop - delta;
        if (overlapRows < 14)
        {
            return (false, 255, 0, 0);
        }

        var rowStep = Math.Max(1, overlapRows / 120);
        var colStep = Math.Max(1, (_matchX1 - _matchX0) / 120);
        var fgTotal = 0;
        var fgMatched = 0;
        long fgErrSum = 0;

        for (var y = matchTop + delta; y < activeBottom; y += rowStep)
        {
            var pRow = y * _stride;
            var cSameRow = y * _stride;
            var cShiftRow = (y - delta) * _stride;
            var pPrevShiftRow = (y - delta) * _stride;
            for (var x = _matchX0; x < _matchX1; x += colStep)
            {
                var ox = x * 4;
                var staticAtY = Math.Max(
                    Math.Abs(prev[pRow + ox] - curr[cSameRow + ox]),
                    Math.Max(Math.Abs(prev[pRow + ox + 1] - curr[cSameRow + ox + 1]), Math.Abs(prev[pRow + ox + 2] - curr[cSameRow + ox + 2]))) <= MovingPixelThreshold;
                if (staticAtY) continue;

                var staticAtShift = Math.Max(
                    Math.Abs(prev[pPrevShiftRow + ox] - curr[cShiftRow + ox]),
                    Math.Max(Math.Abs(prev[pPrevShiftRow + ox + 1] - curr[cShiftRow + ox + 1]), Math.Abs(prev[pPrevShiftRow + ox + 2] - curr[cShiftRow + ox + 2]))) <= MovingPixelThreshold;
                if (staticAtShift) continue;

                var err = (Math.Abs(prev[pRow + ox] - curr[cShiftRow + ox])
                    + Math.Abs(prev[pRow + ox + 1] - curr[cShiftRow + ox + 1])
                    + Math.Abs(prev[pRow + ox + 2] - curr[cShiftRow + ox + 2])) / 3;
                fgTotal++;
                fgErrSum += err;
                if (err <= 10)
                {
                    fgMatched++;
                }
            }
        }

        if (fgTotal < 25)
        {
            return (false, 255, 0, 0);
        }
        var meanErr = (double)fgErrSum / fgTotal;
        var matchRatio = (double)fgMatched / fgTotal;
        return (matchRatio >= 0.72 && meanErr <= 11.0, meanErr, matchRatio, fgMatched);
    }

    private (bool Found, int DeltaY, double Error) EstimateShiftByDirectOverlap(
        byte[] prev,
        byte[] prevRgb,
        byte[] curr,
        byte[] currRgb,
        int activeTop,
        int activeBottom)
    {
        var activeH = activeBottom - activeTop;
        var stripHeight = Math.Clamp(activeH / 3, 20, 88);
        if (stripHeight > activeH - 8)
        {
            stripHeight = Math.Max(12, activeH - 8);
        }

        var anchorY = SelectAnchorStripY(prevRgb, activeTop, activeBottom, stripHeight);
        var maxDelta = anchorY - activeTop;
        if (maxDelta < 1)
        {
            return (false, 0, 255);
        }

        const int topK = 6;
        Span<int> bestDeltas = stackalloc int[topK];
        Span<long> bestScores = stackalloc long[topK];
        for (var i = 0; i < topK; i++)
        {
            bestDeltas[i] = -1;
            bestScores[i] = long.MaxValue;
        }

        var stripRowStep = stripHeight >= 48 ? 2 : 1;
        for (var d = 1; d <= maxDelta; d++)
        {
            var currStart = anchorY - d;
            long score = 0;
            for (var r = 0; r < stripHeight; r += stripRowStep)
            {
                var pOff = (anchorY + r) * GridCols * 3;
                var cOff = (currStart + r) * GridCols * 3;
                for (var c = 0; c < GridCols * 3; c += 3)
                {
                    score += Math.Abs(prevRgb[pOff + c] - currRgb[cOff + c])
                        + Math.Abs(prevRgb[pOff + c + 1] - currRgb[cOff + c + 1])
                        + Math.Abs(prevRgb[pOff + c + 2] - currRgb[cOff + c + 2]);
                }
            }

            if (score < bestScores[topK - 1])
            {
                var pos = topK - 1;
                while (pos > 0 && score < bestScores[pos - 1])
                {
                    bestScores[pos] = bestScores[pos - 1];
                    bestDeltas[pos] = bestDeltas[pos - 1];
                    pos--;
                }
                bestScores[pos] = score;
                bestDeltas[pos] = d;
            }
        }

        var bestFound = false;
        var bestDelta = 0;
        var bestErr = double.MaxValue;
        var bestOverlap = 0;

        for (var i = 0; i < topK; i++)
        {
            var cand = bestDeltas[i];
            if (cand <= 0) continue;
            for (var refine = -1; refine <= 1; refine++)
            {
                var d = cand + refine;
                if (d < 1 || d >= activeH - 12) continue;

                var (ok, meanErr, overlapRows) = VerifyFullOverlap(prev, curr, activeTop, activeBottom, d);
                if (!ok) continue;

                if (!bestFound || meanErr < bestErr - 0.35 || (Math.Abs(meanErr - bestErr) <= 0.35 && overlapRows > bestOverlap))
                {
                    bestFound = true;
                    bestDelta = d;
                    bestErr = meanErr;
                    bestOverlap = overlapRows;
                }
            }
        }

        return (bestFound, bestDelta, bestErr);
    }

    private static int SelectAnchorStripY(byte[] gridRgb, int activeTop, int activeBottom, int stripHeight)
    {
        var minY = activeTop + Math.Max(8, (activeBottom - activeTop) / 5);
        var defaultY = activeBottom - stripHeight - Math.Min(12, Math.Max(0, (activeBottom - activeTop - stripHeight) / 8));
        if (defaultY < minY) defaultY = Math.Max(activeTop + 1, activeBottom - stripHeight);

        var bestY = defaultY;
        var bestEnergy = ComputeStripEnergy(gridRgb, defaultY, stripHeight);
        if (bestEnergy >= 6.0)
        {
            return defaultY;
        }

        var step = Math.Max(8, stripHeight / 3);
        for (var y = defaultY - step; y >= minY; y -= step)
        {
            var energy = ComputeStripEnergy(gridRgb, y, stripHeight);
            if (energy > bestEnergy)
            {
                bestEnergy = energy;
                bestY = y;
                if (bestEnergy >= 8.0) break;
            }
        }
        return bestY;
    }

    private static double ComputeStripEnergy(byte[] gridRgb, int startRow, int stripHeight)
    {
        long sum = 0;
        var samples = 0;
        for (var r = 0; r < stripHeight; r += 2)
        {
            var rowOff = (startRow + r) * GridCols * 3;
            for (var c = 1; c < GridCols; c++)
            {
                var p = rowOff + c * 3;
                var prev = p - 3;
                sum += Math.Abs(gridRgb[p + 1] - gridRgb[prev + 1]);
                samples++;
            }
        }
        return samples > 0 ? (double)sum / samples : 0;
    }

    private (bool Ok, double MeanError, int OverlapRows) VerifyFullOverlap(
        byte[] prev,
        byte[] curr,
        int activeTop,
        int activeBottom,
        int delta)
    {
        var overlapRows = activeBottom - activeTop - delta;
        if (overlapRows < 14)
        {
            return (false, 255, 0);
        }

        var rowStep = Math.Max(1, overlapRows / 96);
        var colStep = Math.Max(1, (_matchX1 - _matchX0) / 96);
        var testedRows = 0;
        var inlierRows = 0;
        double sumErr = 0;

        for (var y = activeTop + delta; y < activeBottom; y += rowStep)
        {
            var err = ComputeRowDiff(prev, y, curr, y - delta, colStep);
            sumErr += err;
            testedRows++;
            if (err <= DirectMatchInlierRowMax)
            {
                inlierRows++;
            }
        }

        if (testedRows == 0)
        {
            return (false, 255, 0);
        }

        var meanErr = sumErr / testedRows;
        var inlierRatio = (double)inlierRows / testedRows;
        var ok = meanErr <= DirectMatchMeanMax && inlierRatio >= DirectMatchInlierMin;
        return (ok, meanErr, overlapRows);
    }

    private void DetectStaticBands(byte[] prev, byte[] curr, out int topStatic, out int bottomStatic)
    {
        var sampleStep = Math.Max(1, (_matchX1 - _matchX0) / 96);
        var maxTop = _height / 3;
        topStatic = 0;
        while (topStatic < maxTop && ComputeRowDiff(prev, topStatic, curr, topStatic, sampleStep) <= RowChangedMeanThreshold)
        {
            topStatic++;
        }
        if (topStatic > 0 && !HasNonUniformContent(prev, 0, topStatic))
        {
            topStatic = 0;
        }

        var maxBottom = _height / 3;
        bottomStatic = 0;
        while (bottomStatic < maxBottom
            && _height - 1 - bottomStatic > topStatic + 32
            && ComputeRowDiff(prev, _height - 1 - bottomStatic, curr, _height - 1 - bottomStatic, sampleStep) <= RowChangedMeanThreshold)
        {
            bottomStatic++;
        }
        if (bottomStatic > 0 && !HasNonUniformContent(curr, _height - bottomStatic, bottomStatic))
        {
            bottomStatic = 0;
        }
    }

    private bool HasNonUniformContent(byte[] frame, int startRow, int rowCount)
    {
        if (rowCount <= 0) return false;
        var sampleStep = Math.Max(1, (_matchX1 - _matchX0) / 48);
        var rowStep = Math.Max(1, rowCount / 12);
        var texturedPixels = 0;
        for (var y = startRow; y < startRow + rowCount; y += rowStep)
        {
            var rowBase = y * _stride;
            var prevLuma = -1;
            for (var x = _matchX0; x < _matchX1; x += sampleStep)
            {
                var p = rowBase + x * 4;
                var luma = (frame[p] + frame[p + 1] * 2 + frame[p + 2]) >> 2;
                if (prevLuma >= 0 && Math.Abs(luma - prevLuma) >= 12)
                {
                    texturedPixels++;
                    if (texturedPixels >= 6) return true;
                }
                prevLuma = luma;
            }
        }
        return false;
    }

    private void TrimTailRows(int rowsToTrim)
    {
        var remaining = rowsToTrim;
        while (remaining > 0 && _stitchedChunks.Count > 0)
        {
            var lastIdx = _stitchedChunks.Count - 1;
            var chunk = _stitchedChunks[lastIdx];
            var chunkRows = chunk.Length / _stride;
            if (chunkRows <= remaining)
            {
                _stitchedChunks.RemoveAt(lastIdx);
                _stitchedHeight -= chunkRows;
                remaining -= chunkRows;
            }
            else
            {
                var keepRows = chunkRows - remaining;
                var trimmed = new byte[keepRows * _stride];
                Buffer.BlockCopy(chunk, 0, trimmed, 0, trimmed.Length);
                _stitchedChunks[lastIdx] = trimmed;
                _stitchedHeight -= remaining;
                remaining = 0;
            }
        }
    }

    private byte[] SliceRows(byte[] frame, int startRow, int rowCount)
    {
        var slice = new byte[rowCount * _stride];
        Buffer.BlockCopy(frame, startRow * _stride, slice, 0, slice.Length);
        return slice;
    }

    private void CopyBgraChunkToBgr24(byte[] bgra, int rows, byte[] bgr24, ref int dstRow, int bgrStride)
    {
        var maxRows = bgr24.Length / bgrStride;
        for (var r = 0; r < rows && dstRow < maxRows; r++)
        {
            var srcBase = r * _stride;
            var dstBase = dstRow * bgrStride;
            for (var x = 0; x < _width; x++)
            {
                var s = srcBase + x * 4;
                var d = dstBase + x * 3;
                bgr24[d] = bgra[s];
                bgr24[d + 1] = bgra[s + 1];
                bgr24[d + 2] = bgra[s + 2];
            }
            dstRow++;
        }
    }

    private double ComputeRowDiff(byte[] a, int rowA, byte[] b, int rowB, int colStep)
    {
        var offA = rowA * _stride;
        var offB = rowB * _stride;
        long sum = 0;
        var count = 0;
        for (var x = _matchX0; x < _matchX1; x += colStep)
        {
            var pa = offA + x * 4;
            var pb = offB + x * 4;
            sum += Math.Abs(a[pa] - b[pb]);
            sum += Math.Abs(a[pa + 1] - b[pb + 1]);
            sum += Math.Abs(a[pa + 2] - b[pb + 2]);
            count += 3;
        }
        return count > 0 ? (double)sum / count : 0;
    }
}
