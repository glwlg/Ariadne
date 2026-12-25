using System.Runtime.InteropServices;

namespace Fancun.CaptureHost;

/// <summary>
/// Zero-dependency Windows WASAPI audio capturer supporting system audio loopback,
/// microphone capture, and simultaneous mixed capture.
/// Outputs steady 20ms chunks of 48kHz stereo 16-bit PCM synchronized to the recording clock,
/// automatically filling silence when loopback is idle so MP4 AAC timestamps stay continuous.
/// </summary>
internal sealed class WasapiAudioCapturer : IDisposable
{
    private const int SampleRate = 48_000;
    private const int Channels = 2;
    private const int BytesPerFrame = Channels * 2; // 16-bit stereo = 4 bytes/frame
    private const int ChunkFrames = SampleRate / 50; // 20ms = 960 frames
    private const int ChunkBytes = ChunkFrames * BytesPerFrame; // 3840 bytes
    private const long ChunkDurationHns = 200_000; // 20ms in 100ns units
    private const int MaxQueueBytes = ChunkBytes * 15; // Cap FIFO at 300ms to prevent drift

    private const uint AudclntBufferFlagsSilent = 0x00000002u;
    private const uint AudclntStreamFlagsLoopback = 0x00020000u;
    private const uint AudclntStreamFlagsSrcDefaultQuality = 0x08000000u;
    private const uint AudclntStreamFlagsAutoConvertPcm = 0x80000000u;

    private readonly WasapiSource? _systemSource;
    private readonly WasapiSource? _micSource;
    private Thread? _thread;
    private volatile bool _stopped;
    private bool _disposed;

    public string? FallbackNotice { get; }

    private WasapiAudioCapturer(WasapiSource? systemSource, WasapiSource? micSource, string? fallbackNotice)
    {
        _systemSource = systemSource;
        _micSource = micSource;
        FallbackNotice = fallbackNotice;
    }

    public static bool TryCreate(RegionRecordAudioMode mode, out WasapiAudioCapturer? capturer, out string? notice)
    {
        capturer = null;
        notice = null;
        if (mode == RegionRecordAudioMode.None)
        {
            return false;
        }

        WasapiSource? sys = null;
        WasapiSource? mic = null;
        var wantSys = mode is RegionRecordAudioMode.System or RegionRecordAudioMode.SystemAndMicrophone;
        var wantMic = mode is RegionRecordAudioMode.Microphone or RegionRecordAudioMode.SystemAndMicrophone;

        if (wantSys)
        {
            sys = WasapiSource.TryOpen(dataFlow: 0, loopback: true);
        }
        if (wantMic)
        {
            mic = WasapiSource.TryOpen(dataFlow: 1, loopback: false);
        }

        if (sys == null && mic == null)
        {
            notice = mode switch
            {
                RegionRecordAudioMode.Microphone => "未检测到可用麦克风，已切换为静音录制",
                RegionRecordAudioMode.System => "未检测到系统音频设备，已切换为静音录制",
                _ => "未检测到音频设备，已切换为静音录制"
            };
            return false;
        }

        if (wantSys && sys == null)
        {
            notice = "系统音频不可用，已仅录麦克风";
        }
        else if (wantMic && mic == null)
        {
            notice = "未检测到麦克风，已仅录系统声";
        }

        capturer = new WasapiAudioCapturer(sys, mic, notice);
        return true;
    }

    public void Start(
        Func<long> getActiveTimeHns,
        Func<bool> isPaused,
        ManualResetEventSlim stopSignal,
        Action<byte[], int, long, long> onPcmChunk)
    {
        if (_disposed || _thread != null) return;
        _systemSource?.Start();
        _micSource?.Start();

        _thread = new Thread(() => RunLoop(getActiveTimeHns, isPaused, stopSignal, onPcmChunk))
        {
            IsBackground = true,
            Name = "FancunRegionAudio",
            Priority = ThreadPriority.AboveNormal
        };
        _thread.SetApartmentState(ApartmentState.MTA);
        _thread.Start();
    }

    private void RunLoop(
        Func<long> getActiveTimeHns,
        Func<bool> isPaused,
        ManualResetEventSlim stopSignal,
        Action<byte[], int, long, long> onPcmChunk)
    {
        var sysQueue = _systemSource != null ? new ByteFifo(MaxQueueBytes) : null;
        var micQueue = _micSource != null ? new ByteFifo(MaxQueueBytes) : null;
        var bufA = new byte[ChunkBytes];
        var bufB = new byte[ChunkBytes];
        var mixed = new byte[ChunkBytes];
        long nextTimestampHns = 0;

        try
        {
            while (!_stopped && !stopSignal.IsSet)
            {
                if (isPaused())
                {
                    _systemSource?.DrainDiscard();
                    _micSource?.DrainDiscard();
                    sysQueue?.Clear();
                    micQueue?.Clear();
                    stopSignal.Wait(20);
                    continue;
                }

                if (_systemSource != null && sysQueue != null)
                {
                    _systemSource.DrainInto(sysQueue);
                }
                if (_micSource != null && micQueue != null)
                {
                    _micSource.DrainInto(micQueue);
                }

                var activeHns = getActiveTimeHns();
                while (activeHns >= nextTimestampHns + ChunkDurationHns && !_stopped && !stopSignal.IsSet)
                {
                    if (sysQueue != null && micQueue != null)
                    {
                        sysQueue.ReadOrPadSilence(bufA, ChunkBytes);
                        micQueue.ReadOrPadSilence(bufB, ChunkBytes);
                        AudioMixer.MixPcm16Stereo(bufA, bufB, mixed);
                        onPcmChunk(mixed, ChunkBytes, nextTimestampHns, ChunkDurationHns);
                    }
                    else if (sysQueue != null)
                    {
                        sysQueue.ReadOrPadSilence(bufA, ChunkBytes);
                        onPcmChunk(bufA, ChunkBytes, nextTimestampHns, ChunkDurationHns);
                    }
                    else if (micQueue != null)
                    {
                        micQueue.ReadOrPadSilence(bufB, ChunkBytes);
                        onPcmChunk(bufB, ChunkBytes, nextTimestampHns, ChunkDurationHns);
                    }
                    nextTimestampHns += ChunkDurationHns;
                }

                stopSignal.Wait(10);
            }
        }
        catch
        {
            // Audio capture failures must not abort video recording.
        }
    }

    public void Stop()
    {
        _stopped = true;
        if (_thread != null && _thread.IsAlive)
        {
            _thread.Join(TimeSpan.FromMilliseconds(500));
        }
        _systemSource?.Stop();
        _micSource?.Stop();
    }

    public void Dispose()
    {
        if (_disposed) return;
        _disposed = true;
        Stop();
        _systemSource?.Dispose();
        _micSource?.Dispose();
    }

    private sealed class ByteFifo
    {
        private readonly byte[] _buf;
        private int _head;
        private int _count;

        public ByteFifo(int capacity)
        {
            _buf = new byte[capacity];
        }

        public void Clear()
        {
            _head = 0;
            _count = 0;
        }

        public void Write(byte[] src, int offset, int length)
        {
            if (length <= 0) return;
            if (length >= _buf.Length)
            {
                Buffer.BlockCopy(src, offset + (length - _buf.Length), _buf, 0, _buf.Length);
                _head = 0;
                _count = _buf.Length;
                return;
            }
            var overflow = _count + length - _buf.Length;
            if (overflow > 0)
            {
                _head = (_head + overflow) % _buf.Length;
                _count -= overflow;
            }
            var tail = (_head + _count) % _buf.Length;
            var first = Math.Min(length, _buf.Length - tail);
            Buffer.BlockCopy(src, offset, _buf, tail, first);
            var remain = length - first;
            if (remain > 0)
            {
                Buffer.BlockCopy(src, offset + first, _buf, 0, remain);
            }
            _count += length;
        }

        public void WriteSilence(int length)
        {
            if (length <= 0) return;
            if (length >= _buf.Length)
            {
                Array.Clear(_buf);
                _head = 0;
                _count = _buf.Length;
                return;
            }
            var overflow = _count + length - _buf.Length;
            if (overflow > 0)
            {
                _head = (_head + overflow) % _buf.Length;
                _count -= overflow;
            }
            var tail = (_head + _count) % _buf.Length;
            var first = Math.Min(length, _buf.Length - tail);
            Array.Clear(_buf, tail, first);
            var remain = length - first;
            if (remain > 0)
            {
                Array.Clear(_buf, 0, remain);
            }
            _count += length;
        }

        public void ReadOrPadSilence(byte[] dest, int length)
        {
            var toRead = Math.Min(length, _count);
            if (toRead > 0)
            {
                var first = Math.Min(toRead, _buf.Length - _head);
                Buffer.BlockCopy(_buf, _head, dest, 0, first);
                var remain = toRead - first;
                if (remain > 0)
                {
                    Buffer.BlockCopy(_buf, 0, dest, first, remain);
                }
                _head = (_head + toRead) % _buf.Length;
                _count -= toRead;
            }
            if (toRead < length)
            {
                Array.Clear(dest, toRead, length - toRead);
            }
        }
    }

    private sealed class WasapiSource : IDisposable
    {
        private IMMDeviceEnumerator? _enumerator;
        private IMMDevice? _device;
        private IAudioClient? _client;
        private IAudioCaptureClient? _capture;
        private byte[] _scratch = new byte[ChunkBytes * 4];
        private bool _started;
        private bool _disposed;

        public static WasapiSource? TryOpen(int dataFlow, bool loopback)
        {
            var src = new WasapiSource();
            try
            {
                src._enumerator = (IMMDeviceEnumerator)new MMDeviceEnumeratorCom();
                var hr = src._enumerator.GetDefaultAudioEndpoint(dataFlow, 0, out src._device);
                if (hr < 0 || src._device == null)
                {
                    src.Dispose();
                    return null;
                }

                var iidClient = new Guid("1CB9AD4C-DBFA-4c32-B178-C2F568A703B2");
                hr = src._device.Activate(ref iidClient, 23, IntPtr.Zero, out var clientObj);
                if (hr < 0 || clientObj is not IAudioClient client)
                {
                    src.Dispose();
                    return null;
                }
                src._client = client;

                var fmt = new WAVEFORMATEX
                {
                    wFormatTag = 1, // WAVE_FORMAT_PCM
                    nChannels = Channels,
                    nSamplesPerSec = SampleRate,
                    wBitsPerSample = 16,
                    nBlockAlign = BytesPerFrame,
                    nAvgBytesPerSec = SampleRate * BytesPerFrame,
                    cbSize = 0
                };

                uint flags = AudclntStreamFlagsAutoConvertPcm | AudclntStreamFlagsSrcDefaultQuality;
                if (loopback)
                {
                    flags |= AudclntStreamFlagsLoopback;
                }

                // 200ms shared-mode engine buffer
                hr = client.Initialize(0, flags, 2_000_000L, 0, ref fmt, IntPtr.Zero);
                if (hr < 0)
                {
                    src.Dispose();
                    return null;
                }

                var iidCapture = new Guid("C8ADBD64-E71E-48a0-A4DE-185C395CD317");
                hr = client.GetService(ref iidCapture, out var capObj);
                if (hr < 0 || capObj is not IAudioCaptureClient capture)
                {
                    src.Dispose();
                    return null;
                }
                src._capture = capture;
                return src;
            }
            catch
            {
                src.Dispose();
                return null;
            }
        }

        public void Start()
        {
            if (_client != null && !_started)
            {
                _ = _client.Start();
                _started = true;
            }
        }

        public void Stop()
        {
            if (_client != null && _started)
            {
                _ = _client.Stop();
                _started = false;
            }
        }

        public void DrainInto(ByteFifo fifo)
        {
            if (_capture == null || _disposed) return;
            while (_capture.GetNextPacketSize(out var nextFrames) == 0 && nextFrames > 0)
            {
                if (_capture.GetBuffer(out var dataPtr, out var frames, out var flags, out _, out _) != 0)
                {
                    break;
                }
                try
                {
                    var byteLen = (int)(frames * BytesPerFrame);
                    if (byteLen > 0)
                    {
                        if ((flags & AudclntBufferFlagsSilent) != 0 || dataPtr == IntPtr.Zero)
                        {
                            fifo.WriteSilence(byteLen);
                        }
                        else
                        {
                            if (_scratch.Length < byteLen)
                            {
                                _scratch = new byte[byteLen];
                            }
                            Marshal.Copy(dataPtr, _scratch, 0, byteLen);
                            fifo.Write(_scratch, 0, byteLen);
                        }
                    }
                }
                finally
                {
                    _ = _capture.ReleaseBuffer(frames);
                }
            }
        }

        public void DrainDiscard()
        {
            if (_capture == null || _disposed) return;
            while (_capture.GetNextPacketSize(out var nextFrames) == 0 && nextFrames > 0)
            {
                if (_capture.GetBuffer(out _, out var frames, out _, out _, out _) != 0)
                {
                    break;
                }
                _ = _capture.ReleaseBuffer(frames);
            }
        }

        public void Dispose()
        {
            if (_disposed) return;
            _disposed = true;
            Stop();
            ReleaseCom(ref _capture);
            ReleaseCom(ref _client);
            ReleaseCom(ref _device);
            ReleaseCom(ref _enumerator);
        }

        private static void ReleaseCom<T>(ref T? obj) where T : class
        {
            if (obj != null)
            {
                try { Marshal.ReleaseComObject(obj); }
                catch { }
                obj = null;
            }
        }
    }

    [StructLayout(LayoutKind.Sequential)]
    private struct WAVEFORMATEX
    {
        public ushort wFormatTag;
        public ushort nChannels;
        public uint nSamplesPerSec;
        public uint nAvgBytesPerSec;
        public ushort nBlockAlign;
        public ushort wBitsPerSample;
        public ushort cbSize;
    }

    [ComImport, Guid("BCDE0395-E52F-467C-8E3D-C4579291692E")]
    private class MMDeviceEnumeratorCom { }

    [ComImport, Guid("A95664D2-9614-4F35-A746-DE8DB63617E6"), InterfaceType(ComInterfaceType.InterfaceIsIUnknown)]
    private interface IMMDeviceEnumerator
    {
        [PreserveSig] int EnumAudioEndpoints(int dataFlow, uint dwStateMask, out IntPtr ppDevices);
        [PreserveSig] int GetDefaultAudioEndpoint(int dataFlow, int role, [MarshalAs(UnmanagedType.Interface)] out IMMDevice ppEndpoint);
    }

    [ComImport, Guid("D666063F-1587-4E43-81F1-B948E807363F"), InterfaceType(ComInterfaceType.InterfaceIsIUnknown)]
    private interface IMMDevice
    {
        [PreserveSig] int Activate(ref Guid iid, uint dwClsCtx, IntPtr pActivationParams, [MarshalAs(UnmanagedType.IUnknown)] out object ppInterface);
    }

    [ComImport, Guid("1CB9AD4C-DBFA-4c32-B178-C2F568A703B2"), InterfaceType(ComInterfaceType.InterfaceIsIUnknown)]
    private interface IAudioClient
    {
        [PreserveSig] int Initialize(int ShareMode, uint StreamFlags, long hnsBufferDuration, long hnsPeriodicity, ref WAVEFORMATEX pFormat, IntPtr AudioSessionGuid);
        [PreserveSig] int GetBufferSize(out uint pNumBufferFrames);
        [PreserveSig] int GetStreamLatency(out long phnsLatency);
        [PreserveSig] int GetCurrentPadding(out uint pNumPaddingFrames);
        [PreserveSig] int IsFormatSupported(int ShareMode, ref WAVEFORMATEX pFormat, out IntPtr ppClosestMatch);
        [PreserveSig] int GetMixFormat(out IntPtr ppDeviceFormat);
        [PreserveSig] int GetDevicePeriod(out long phnsDefaultDevicePeriod, out long phnsMinimumDevicePeriod);
        [PreserveSig] int Start();
        [PreserveSig] int Stop();
        [PreserveSig] int Reset();
        [PreserveSig] int SetEventHandle(IntPtr eventHandle);
        [PreserveSig] int GetService(ref Guid riid, [MarshalAs(UnmanagedType.IUnknown)] out object ppv);
    }

    [ComImport, Guid("C8ADBD64-E71E-48a0-A4DE-185C395CD317"), InterfaceType(ComInterfaceType.InterfaceIsIUnknown)]
    private interface IAudioCaptureClient
    {
        [PreserveSig] int GetBuffer(out IntPtr ppData, out uint pNumFramesToRead, out uint pdwFlags, out ulong pu64DevicePosition, out ulong pu64QPCPosition);
        [PreserveSig] int ReleaseBuffer(uint NumFramesRead);
        [PreserveSig] int GetNextPacketSize(out uint pNumFramesInNextPacket);
    }
}
