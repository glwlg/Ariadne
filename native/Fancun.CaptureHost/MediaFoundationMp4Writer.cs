using System.Runtime.InteropServices;

namespace Fancun.CaptureHost;

/// <summary>
/// Zero-dependency Windows Media Foundation H.264 + optional AAC-LC MP4 writer.
/// Features H.264 Main Profile, non-throttled live sink writing,
/// hardware-accelerated encoding with software MFT fallback, and thread-safe video/audio muxing.
/// </summary>
internal sealed class MediaFoundationMp4Writer : IDisposable
{
    public const uint AudioSampleRate = 48_000;
    public const uint AudioChannels = 2;
    public const uint AudioBitsPerSample = 16;
    public const uint AudioBytesPerSecondPcm = AudioSampleRate * AudioChannels * (AudioBitsPerSample / 8);
    private const uint AudioBitrateBytesPerSecondAac = 16_000; // 128 kbps AAC-LC
    private const uint MfVersion = 0x00020070;

    // Video & container GUIDs (verified against Windows SDK 10.0.26100.0 mfapi.h / mfidl.h / mfreadwrite.h)
    private static readonly Guid MF_MT_MAJOR_TYPE = new("48eba18e-f8c9-4687-bf11-0a74c9f96a8f");
    private static readonly Guid MF_MT_SUBTYPE = new("f7e34c9a-42e8-4714-b74b-cb29d72c35e5");
    private static readonly Guid MF_MT_AVG_BITRATE = new("20332624-fb0d-4d9e-bd0d-cbf6786c102e");
    private static readonly Guid MF_MT_INTERLACE_MODE = new("e2724bb8-e676-4806-b4b2-a8d6efb44ccd");
    private static readonly Guid MF_MT_FRAME_SIZE = new("1652c33d-d6b2-4012-b834-72030849a37d");
    private static readonly Guid MF_MT_FRAME_RATE = new("c459a2e8-3d2c-4e44-b132-fee5156c7bb0");
    private static readonly Guid MF_MT_PIXEL_ASPECT_RATIO = new("c6376a1e-8d0a-4027-be45-6d9a0ad39bb6");
    private static readonly Guid MF_MT_DEFAULT_STRIDE = new("644b4e48-1e02-4516-b0eb-c01ca9d49ac6");
    private static readonly Guid MF_MT_MPEG2_PROFILE = new("ad76a80b-2d5c-4e0b-b375-64e520137036");
    private static readonly Guid MF_READWRITE_ENABLE_HARDWARE_TRANSFORMS = new("a634a91c-822b-41b9-a494-4de4643612b0");
    private static readonly Guid MF_SINK_WRITER_DISABLE_THROTTLING = new("08b845d8-2b74-4afe-9d53-be16d2d5ae4f");
    private static readonly Guid MFMediaType_Video = new("73646976-0000-0010-8000-00aa00389b71");
    private static readonly Guid MFVideoFormat_H264 = new("34363248-0000-0010-8000-00aa00389b71");
    private static readonly Guid MFVideoFormat_RGB32 = new("00000016-0000-0010-8000-00aa00389b71");

    // Audio GUIDs
    private static readonly Guid MFMediaType_Audio = new("73647561-0000-0010-8000-00aa00389b71");
    private static readonly Guid MFAudioFormat_PCM = new("00000001-0000-0010-8000-00aa00389b71");
    private static readonly Guid MFAudioFormat_AAC = new("00001610-0000-0010-8000-00aa00389b71");
    private static readonly Guid MF_MT_AUDIO_NUM_CHANNELS = new("37e48bf5-645e-4c5b-89de-ada9e29b696a");
    private static readonly Guid MF_MT_AUDIO_SAMPLES_PER_SECOND = new("5faeeae7-0290-4c31-9e8a-c534f68d9dba");
    private static readonly Guid MF_MT_AUDIO_AVG_BYTES_PER_SECOND = new("1aab75c8-cfef-451c-ab95-ac034b8e1731");
    private static readonly Guid MF_MT_AUDIO_BITS_PER_SAMPLE = new("f2deb57f-40fa-4764-aa33-ed4f2d1ff669");
    private static readonly Guid MF_MT_AAC_PAYLOAD_TYPE = new("bfbabe79-7434-4d1c-94f0-72a3b9e17188");
    private static readonly Guid MF_MT_AAC_AUDIO_PROFILE_LEVEL_INDICATION = new("7632f0e6-9538-4d61-acda-ea29c8c14456");

    private readonly object _writeLock = new();
    private readonly int _width;
    private readonly int _height;
    private readonly int _frameBytes;
    private IMFSinkWriter? _writer;
    private uint _videoStreamIndex;
    private uint _audioStreamIndex;
    private bool _audioEnabled;
    private bool _mfStarted;
    private bool _finalized;
    private bool _disposed;

    public int FrameCount { get; private set; }
    public bool AudioEnabled => _audioEnabled;

    public MediaFoundationMp4Writer(string outputPath, int width, int height, int fps, bool enableAudio = false)
    {
        if (width < 16 || height < 16 || (width & 1) != 0 || (height & 1) != 0)
        {
            throw new ArgumentException($"H.264 MP4 requires even dimensions >= 16, got {width}x{height}.");
        }
        _width = width;
        _height = height;
        _frameBytes = width * height * 4;

        Check(MFStartup(MfVersion, 0), "MFStartup");
        _mfStarted = true;

        var clampedFps = (uint)Math.Clamp(fps, 1, 60);
        try
        {
            InitializeWriter(outputPath, (uint)width, (uint)height, clampedFps, enableHardware: true, enableAudio: enableAudio);
        }
        catch
        {
            ReleaseWriter();
            try
            {
                InitializeWriter(outputPath, (uint)width, (uint)height, clampedFps, enableHardware: false, enableAudio: enableAudio);
            }
            catch
            {
                if (enableAudio)
                {
                    // Last-resort fallback without audio stream if AAC MFT is unavailable on this OS build.
                    ReleaseWriter();
                    try
                    {
                        InitializeWriter(outputPath, (uint)width, (uint)height, clampedFps, enableHardware: false, enableAudio: false);
                        return;
                    }
                    catch
                    {
                        Dispose();
                        throw;
                    }
                }
                Dispose();
                throw;
            }
        }
    }

    private void InitializeWriter(string outputPath, uint width, uint height, uint fps, bool enableHardware, bool enableAudio)
    {
        IMFAttributes? attrs = null;
        IMFMediaType? outVideo = null;
        IMFMediaType? inVideo = null;
        IMFMediaType? outAudio = null;
        IMFMediaType? inAudio = null;
        try
        {
            Check(MFCreateAttributes(out attrs, 2), "MFCreateAttributes");
            var gHw = MF_READWRITE_ENABLE_HARDWARE_TRANSFORMS;
            Check(attrs.SetUINT32(ref gHw, enableHardware ? 1u : 0u), "EnableHardwareTransforms");
            var gThrottle = MF_SINK_WRITER_DISABLE_THROTTLING;
            _ = attrs.SetUINT32(ref gThrottle, 1u);

            Check(MFCreateSinkWriterFromURL(outputPath, IntPtr.Zero, attrs, out _writer), "MFCreateSinkWriterFromURL");

            // 1. Video stream (H.264 Main Profile <- top-down RGB32)
            Check(MFCreateMediaType(out outVideo), "MFCreateMediaType(outVideo)");
            var gMaj = MF_MT_MAJOR_TYPE;
            var gVid = MFMediaType_Video;
            var gSub = MF_MT_SUBTYPE;
            var gH264 = MFVideoFormat_H264;
            var gBr = MF_MT_AVG_BITRATE;
            var gInt = MF_MT_INTERLACE_MODE;
            var gSz = MF_MT_FRAME_SIZE;
            var gFr = MF_MT_FRAME_RATE;
            var gPar = MF_MT_PIXEL_ASPECT_RATIO;
            var gProf = MF_MT_MPEG2_PROFILE;

            Check(outVideo.SetGUID(ref gMaj, ref gVid), "OutMajor");
            Check(outVideo.SetGUID(ref gSub, ref gH264), "OutSub");
            Check(outVideo.SetUINT32(ref gBr, RegionRecordPolicy.EstimateMp4Bitrate((int)width, (int)height, (int)fps)), "OutBitrate");
            Check(outVideo.SetUINT32(ref gInt, 2), "OutInterlaceProgressive");
            _ = outVideo.SetUINT32(ref gProf, 77); // eAVEncH264VProfile_Main
            Check(outVideo.SetUINT64(ref gSz, Pack(width, height)), "OutFrameSize");
            Check(outVideo.SetUINT64(ref gFr, Pack(fps, 1)), "OutFrameRate");
            Check(outVideo.SetUINT64(ref gPar, Pack(1, 1)), "OutPixelAspect");
            Check(_writer.AddStream(outVideo, out _videoStreamIndex), "AddVideoStream");

            Check(MFCreateMediaType(out inVideo), "MFCreateMediaType(inVideo)");
            var gRgb = MFVideoFormat_RGB32;
            var gStride = MF_MT_DEFAULT_STRIDE;
            Check(inVideo.SetGUID(ref gMaj, ref gVid), "InMajor");
            Check(inVideo.SetGUID(ref gSub, ref gRgb), "InSub");
            Check(inVideo.SetUINT32(ref gInt, 2), "InInterlaceProgressive");
            Check(inVideo.SetUINT64(ref gSz, Pack(width, height)), "InFrameSize");
            Check(inVideo.SetUINT64(ref gFr, Pack(fps, 1)), "InFrameRate");
            Check(inVideo.SetUINT64(ref gPar, Pack(1, 1)), "InPixelAspect");
            Check(inVideo.SetUINT32(ref gStride, width * 4), "InDefaultStrideTopDown");
            Check(_writer.SetInputMediaType(_videoStreamIndex, inVideo, IntPtr.Zero), "SetVideoInputMediaType");

            // 2. Optional AAC-LC audio stream (48kHz stereo 128kbps <- 48kHz stereo 16-bit PCM)
            _audioEnabled = false;
            if (enableAudio)
            {
                Check(MFCreateMediaType(out outAudio), "MFCreateMediaType(outAudio)");
                var gAud = MFMediaType_Audio;
                var gAac = MFAudioFormat_AAC;
                var gSr = MF_MT_AUDIO_SAMPLES_PER_SECOND;
                var gCh = MF_MT_AUDIO_NUM_CHANNELS;
                var gBps = MF_MT_AUDIO_BITS_PER_SAMPLE;
                var gAbps = MF_MT_AUDIO_AVG_BYTES_PER_SECOND;
                var gPay = MF_MT_AAC_PAYLOAD_TYPE;
                var gAacProf = MF_MT_AAC_AUDIO_PROFILE_LEVEL_INDICATION;

                Check(outAudio.SetGUID(ref gMaj, ref gAud), "AudioOutMajor");
                Check(outAudio.SetGUID(ref gSub, ref gAac), "AudioOutSub");
                Check(outAudio.SetUINT32(ref gSr, AudioSampleRate), "AudioOutSampleRate");
                Check(outAudio.SetUINT32(ref gCh, AudioChannels), "AudioOutChannels");
                Check(outAudio.SetUINT32(ref gBps, AudioBitsPerSample), "AudioOutBitsPerSample");
                Check(outAudio.SetUINT32(ref gAbps, AudioBitrateBytesPerSecondAac), "AudioOutAvgBytes");
                Check(outAudio.SetUINT32(ref gPay, 0), "AudioOutPayloadType");
                Check(outAudio.SetUINT32(ref gAacProf, 0x29), "AudioOutProfileLevel");
                Check(_writer.AddStream(outAudio, out _audioStreamIndex), "AddAudioStream");

                Check(MFCreateMediaType(out inAudio), "MFCreateMediaType(inAudio)");
                var gPcm = MFAudioFormat_PCM;
                Check(inAudio.SetGUID(ref gMaj, ref gAud), "AudioInMajor");
                Check(inAudio.SetGUID(ref gSub, ref gPcm), "AudioInSub");
                Check(inAudio.SetUINT32(ref gSr, AudioSampleRate), "AudioInSampleRate");
                Check(inAudio.SetUINT32(ref gCh, AudioChannels), "AudioInChannels");
                Check(inAudio.SetUINT32(ref gBps, AudioBitsPerSample), "AudioInBitsPerSample");
                Check(inAudio.SetUINT32(ref gAbps, AudioBytesPerSecondPcm), "AudioInAvgBytes");
                Check(_writer.SetInputMediaType(_audioStreamIndex, inAudio, IntPtr.Zero), "SetAudioInputMediaType");
                _audioEnabled = true;
            }

            Check(_writer.BeginWriting(), "BeginWriting");
        }
        finally
        {
            if (inAudio != null) Marshal.ReleaseComObject(inAudio);
            if (outAudio != null) Marshal.ReleaseComObject(outAudio);
            if (inVideo != null) Marshal.ReleaseComObject(inVideo);
            if (outVideo != null) Marshal.ReleaseComObject(outVideo);
            if (attrs != null) Marshal.ReleaseComObject(attrs);
        }
    }

    public void WriteFrame(byte[] bgraTopDown, long sampleTimeHns, long durationHns)
    {
        if (bgraTopDown.Length < _frameBytes)
        {
            throw new ArgumentException("Frame buffer is smaller than expected.", nameof(bgraTopDown));
        }

        lock (_writeLock)
        {
            if (_disposed || _finalized || _writer == null)
            {
                throw new ObjectDisposedException(nameof(MediaFoundationMp4Writer));
            }
            WriteSampleLocked(_videoStreamIndex, bgraTopDown, _frameBytes, sampleTimeHns, Math.Max(10_000, durationHns));
            FrameCount++;
        }
    }

    public void WriteAudioPcm(byte[] pcmData, int byteCount, long sampleTimeHns, long durationHns)
    {
        if (byteCount <= 0 || byteCount > pcmData.Length) return;

        lock (_writeLock)
        {
            if (!_audioEnabled || _disposed || _finalized || _writer == null)
            {
                return;
            }
            WriteSampleLocked(_audioStreamIndex, pcmData, byteCount, sampleTimeHns, Math.Max(10_000, durationHns));
        }
    }

    private void WriteSampleLocked(uint streamIndex, byte[] data, int length, long sampleTimeHns, long durationHns)
    {
        IMFMediaBuffer? buffer = null;
        IMFSample? sample = null;
        try
        {
            Check(MFCreateMemoryBuffer((uint)length, out buffer), "MFCreateMemoryBuffer");
            Check(buffer.Lock(out var destPtr, out _, out _), "Buffer.Lock");
            try
            {
                Marshal.Copy(data, 0, destPtr, length);
            }
            finally
            {
                _ = buffer.Unlock();
            }
            Check(buffer.SetCurrentLength((uint)length), "Buffer.SetCurrentLength");

            Check(MFCreateSample(out sample), "MFCreateSample");
            Check(sample.AddBuffer(buffer), "Sample.AddBuffer");
            Check(sample.SetSampleTime(Math.Max(0, sampleTimeHns)), "Sample.SetSampleTime");
            Check(sample.SetSampleDuration(durationHns), "Sample.SetSampleDuration");

            Check(_writer!.WriteSample(streamIndex, sample), "WriteSample");
        }
        finally
        {
            if (sample != null) Marshal.ReleaseComObject(sample);
            if (buffer != null) Marshal.ReleaseComObject(buffer);
        }
    }

    public void Complete()
    {
        lock (_writeLock)
        {
            if (_finalized || _disposed || _writer == null)
            {
                return;
            }
            _finalized = true;
            Check(_writer.FinalizeWriter(), "FinalizeWriter");
        }
    }

    public void Dispose()
    {
        lock (_writeLock)
        {
            if (_disposed) return;
            _disposed = true;
            try
            {
                if (!_finalized && _writer != null && FrameCount > 0)
                {
                    _finalized = true;
                    _ = _writer.FinalizeWriter();
                }
            }
            catch
            {
                // Dispose must not throw.
            }
            finally
            {
                ReleaseWriter();
                if (_mfStarted)
                {
                    _mfStarted = false;
                    _ = MFShutdown();
                }
            }
        }
    }

    private void ReleaseWriter()
    {
        if (_writer != null)
        {
            try { Marshal.ReleaseComObject(_writer); }
            catch { }
            _writer = null;
        }
    }

    private static ulong Pack(uint hi, uint lo) => ((ulong)hi << 32) | lo;

    private static void Check(int hr, string op)
    {
        if (hr < 0)
        {
            throw new COMException($"MediaFoundation {op} failed (0x{hr:X8})", hr);
        }
    }

    [DllImport("mfplat.dll")]
    private static extern int MFStartup(uint version, uint dwFlags);

    [DllImport("mfplat.dll")]
    private static extern int MFShutdown();

    [DllImport("mfplat.dll")]
    private static extern int MFCreateAttributes([MarshalAs(UnmanagedType.Interface)] out IMFAttributes attrs, uint cInitialSize);

    [DllImport("mfplat.dll")]
    private static extern int MFCreateMediaType([MarshalAs(UnmanagedType.Interface)] out IMFMediaType mediaType);

    [DllImport("mfplat.dll")]
    private static extern int MFCreateMemoryBuffer(uint cbMaxLength, [MarshalAs(UnmanagedType.Interface)] out IMFMediaBuffer buffer);

    [DllImport("mfplat.dll")]
    private static extern int MFCreateSample([MarshalAs(UnmanagedType.Interface)] out IMFSample sample);

    [DllImport("mfreadwrite.dll", CharSet = CharSet.Unicode)]
    private static extern int MFCreateSinkWriterFromURL(
        string pwszOutputURL,
        IntPtr pByteStream,
        [MarshalAs(UnmanagedType.Interface)] IMFAttributes pAttributes,
        [MarshalAs(UnmanagedType.Interface)] out IMFSinkWriter ppSinkWriter);

    [ComImport, Guid("2cd2d921-c447-44a7-a13c-4adabfc247e3"), InterfaceType(ComInterfaceType.InterfaceIsIUnknown)]
    private interface IMFAttributes
    {
        void GetItem(); void GetItemType(); void CompareItem(); void Compare();
        void GetUINT32(); void GetUINT64(); void GetDouble(); void GetGUID(); void GetStringLength();
        void GetString(); void GetAllocatedString(); void GetBlobSize(); void GetBlob(); void GetAllocatedBlob(); void GetUnknown();
        void SetItem(); void DeleteItem(); void DeleteAllItems();
        [PreserveSig] int SetUINT32(ref Guid guidKey, uint unValue);
        [PreserveSig] int SetUINT64(ref Guid guidKey, ulong unValue);
        void SetDouble();
        [PreserveSig] int SetGUID(ref Guid guidKey, ref Guid guidValue);
    }

    [ComImport, Guid("44ae0fa8-ea31-4109-8d2e-4cae4997c555"), InterfaceType(ComInterfaceType.InterfaceIsIUnknown)]
    private interface IMFMediaType : IMFAttributes
    {
        new void GetItem(); new void GetItemType(); new void CompareItem(); new void Compare();
        new void GetUINT32(); new void GetUINT64(); new void GetDouble(); new void GetGUID(); new void GetStringLength();
        new void GetString(); new void GetAllocatedString(); new void GetBlobSize(); new void GetBlob(); new void GetAllocatedBlob(); new void GetUnknown();
        new void SetItem(); new void DeleteItem(); new void DeleteAllItems();
        [PreserveSig] new int SetUINT32(ref Guid guidKey, uint unValue);
        [PreserveSig] new int SetUINT64(ref Guid guidKey, ulong unValue);
        new void SetDouble();
        [PreserveSig] new int SetGUID(ref Guid guidKey, ref Guid guidValue);
    }

    [ComImport, Guid("045FA593-8799-42b8-BC8D-8968C6453507"), InterfaceType(ComInterfaceType.InterfaceIsIUnknown)]
    private interface IMFMediaBuffer
    {
        [PreserveSig] int Lock(out IntPtr ppbBuffer, out uint pcbMaxLength, out uint pcbCurrentLength);
        [PreserveSig] int Unlock();
        [PreserveSig] int GetCurrentLength(out uint pcbCurrentLength);
        [PreserveSig] int SetCurrentLength(uint cbCurrentLength);
    }

    [ComImport, Guid("c40a00f2-b93a-4d80-ae8c-5a1c634f58e4"), InterfaceType(ComInterfaceType.InterfaceIsIUnknown)]
    private interface IMFSample : IMFAttributes
    {
        new void GetItem(); new void GetItemType(); new void CompareItem(); new void Compare();
        new void GetUINT32(); new void GetUINT64(); new void GetDouble(); new void GetGUID(); new void GetStringLength();
        new void GetString(); new void GetAllocatedString(); new void GetBlobSize(); new void GetBlob(); new void GetAllocatedBlob(); new void GetUnknown();
        new void SetItem(); new void DeleteItem(); new void DeleteAllItems();
        [PreserveSig] new int SetUINT32(ref Guid guidKey, uint unValue);
        [PreserveSig] new int SetUINT64(ref Guid guidKey, ulong unValue);
        new void SetDouble();
        [PreserveSig] new int SetGUID(ref Guid guidKey, ref Guid guidValue);
        void SetString(); void SetBlob(); void SetUnknown(); void LockStore(); void UnlockStore(); void GetCount(); void GetItemByIndex(); void CopyAllItems();
        void GetSampleFlags(); void SetSampleFlags(); void GetSampleTime();
        [PreserveSig] int SetSampleTime(long hnsSampleTime);
        void GetSampleDuration();
        [PreserveSig] int SetSampleDuration(long hnsSampleDuration);
        void GetBufferCount(); void GetBufferByIndex(); void ConvertToContiguousBuffer();
        [PreserveSig] int AddBuffer([MarshalAs(UnmanagedType.Interface)] IMFMediaBuffer pBuffer);
    }

    [ComImport, Guid("3137f1cd-fe5e-4805-a5d8-fb477448cb3d"), InterfaceType(ComInterfaceType.InterfaceIsIUnknown)]
    private interface IMFSinkWriter
    {
        [PreserveSig] int AddStream([MarshalAs(UnmanagedType.Interface)] IMFMediaType pTargetMediaType, out uint pdwStreamIndex);
        [PreserveSig] int SetInputMediaType(uint dwStreamIndex, [MarshalAs(UnmanagedType.Interface)] IMFMediaType pInputMediaType, IntPtr pEncodingParameters);
        [PreserveSig] int BeginWriting();
        [PreserveSig] int WriteSample(uint dwStreamIndex, [MarshalAs(UnmanagedType.Interface)] IMFSample pSample);
        [PreserveSig] int SendStreamTick(uint dwStreamIndex, long llTimestamp);
        [PreserveSig] int PlaceMarker(int dwMarkerType, uint dwStreamIndex, IntPtr pvContext);
        [PreserveSig] int NotifyEndOfSegment(uint dwStreamIndex);
        [PreserveSig] int Flush(uint dwStreamIndex);
        [PreserveSig] int FinalizeWriter();
    }
}
