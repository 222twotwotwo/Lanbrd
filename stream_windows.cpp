// Windows desktop duplication and Media Foundation hardware H.264.
// The capture thread owns all COM references and consumes one frame at a time.
#include <windows.h>
#include <timeapi.h>
#include <d3d11.h>
#include <dxgi1_2.h>

#include <mfapi.h>
#include <mfidl.h>
#include <mferror.h>
#include <mftransform.h>
#include <strmif.h>
#include <codecapi.h>
#include <wrl/client.h>
#include <new>
#include <initializer_list>
using Microsoft::WRL::ComPtr;
// MinGW's strmif.h declares ICodecAPI without its UUID.
__CRT_UUID_DECL(ICodecAPI, 0x901db4c7,0x31ce,0x41a2,0x85,0xdc,0x8f,0xa0,0xbf,0x41,0xb8,0xda)

#define CHECK(expr) do { HRESULT result = (expr); if (FAILED(result)) return result; } while (0)

struct Stream {
    ComPtr<ID3D11Device> gpu;
    ComPtr<ID3D11DeviceContext> context;
    ComPtr<IDXGIOutputDuplication> desktop;
    ComPtr<ID3D11Texture2D> staging, nv12;
    ComPtr<ID3D11VideoDevice> video;
    ComPtr<ID3D11VideoContext> convert;
    ComPtr<ID3D11VideoProcessorEnumerator> formats;
    ComPtr<ID3D11VideoProcessor> scaler;
    ComPtr<ID3D11VideoProcessorOutputView> target;
    ComPtr<IMFActivate> activation;
    ComPtr<IMFTransform> encoder;
    ComPtr<IMFMediaEventGenerator> events;
    UINT width, height, fps;
    LONGLONG pts = 0;
    int credits = 0;
    bool received = false;

    ~Stream() {
        if (encoder) {
            encoder->ProcessMessage(MFT_MESSAGE_COMMAND_FLUSH, 0);
            encoder->ProcessMessage(MFT_MESSAGE_NOTIFY_END_STREAMING, 0);
        }
        if (activation) activation->ShutdownObject();
        if (timer) timeEndPeriod(1);
    }
    bool timer = false;

    HRESULT open(const RECT& rect, UINT w, UINT h, UINT rate, UINT bitrate) {
        width=w; height=h; fps=rate;
        ComPtr<IDXGIFactory1> factory;
        CHECK(CreateDXGIFactory1(IID_PPV_ARGS(&factory)));
        for (UINT i=0; !desktop; ++i) {
            ComPtr<IDXGIAdapter1> adapter;
            CHECK(factory->EnumAdapters1(i, &adapter));
            for (UINT j=0;; ++j) {
                ComPtr<IDXGIOutput> output;
                if (FAILED(adapter->EnumOutputs(j, &output))) break;
                DXGI_OUTPUT_DESC desc{};
                CHECK(output->GetDesc(&desc));
                if (!desc.AttachedToDesktop || !EqualRect(&desc.DesktopCoordinates,&rect)) continue;
                if (desc.Rotation != DXGI_MODE_ROTATION_IDENTITY) return E_NOTIMPL;
                ComPtr<IDXGIOutput1> out;
                CHECK(output.As(&out));
                CHECK(D3D11CreateDevice(adapter.Get(),D3D_DRIVER_TYPE_UNKNOWN,nullptr,
                    D3D11_CREATE_DEVICE_BGRA_SUPPORT | D3D11_CREATE_DEVICE_VIDEO_SUPPORT,
                    nullptr,0,D3D11_SDK_VERSION,&gpu,nullptr,&context));
                CHECK(out->DuplicateOutput(gpu.Get(),&desktop));
                break;
            }
        }
        D3D11_TEXTURE2D_DESC tex{};
        tex.Width=w; tex.Height=h;
        tex.Format=bitrate ? DXGI_FORMAT_NV12 : DXGI_FORMAT_B8G8R8A8_UNORM;
        tex.MipLevels=tex.ArraySize=tex.SampleDesc.Count=1;
        tex.Usage=D3D11_USAGE_STAGING;
        tex.CPUAccessFlags=D3D11_CPU_ACCESS_READ;
        CHECK(gpu->CreateTexture2D(&tex,nullptr,&staging));
        if (!bitrate) return S_OK;

        tex.Usage=D3D11_USAGE_DEFAULT;
        tex.CPUAccessFlags=0;
        tex.BindFlags=D3D11_BIND_RENDER_TARGET;
        CHECK(gpu->CreateTexture2D(&tex,nullptr,&nv12));
        CHECK(gpu.As(&video));
        CHECK(context.As(&convert));
        D3D11_VIDEO_PROCESSOR_CONTENT_DESC desc{};
        desc.InputFrameFormat=D3D11_VIDEO_FRAME_FORMAT_PROGRESSIVE;
        desc.InputWidth=rect.right-rect.left; desc.InputHeight=rect.bottom-rect.top;
        desc.OutputWidth=w; desc.OutputHeight=h;
        desc.InputFrameRate=desc.OutputFrameRate={rate,1};
        CHECK(video->CreateVideoProcessorEnumerator(&desc,&formats));
        CHECK(video->CreateVideoProcessor(formats.Get(),0,&scaler));
        convert->VideoProcessorSetStreamAutoProcessingMode(scaler.Get(),0,FALSE);
        D3D11_VIDEO_PROCESSOR_OUTPUT_VIEW_DESC view{};
        view.ViewDimension=D3D11_VPOV_DIMENSION_TEXTURE2D;
        CHECK(video->CreateVideoProcessorOutputView(nv12.Get(),formats.Get(),&view,&target));

        MFT_REGISTER_TYPE_INFO input{MFMediaType_Video,MFVideoFormat_NV12};
        MFT_REGISTER_TYPE_INFO output{MFMediaType_Video,MFVideoFormat_H264};
        IMFActivate** choices=nullptr;
        UINT count=0;
        CHECK(MFTEnumEx(MFT_CATEGORY_VIDEO_ENCODER,MFT_ENUM_FLAG_HARDWARE|MFT_ENUM_FLAG_SORTANDFILTER,
            &input,&output,&choices,&count));
        HRESULT hr=E_NOINTERFACE;
        for (UINT i=0;i<count;i++) {
            if (!activation) {
                hr=configure(choices[i],bitrate);
                if (SUCCEEDED(hr)) activation=choices[i];
                else {
                    events.Reset(); encoder.Reset();
                    choices[i]->ShutdownObject();
                }
            }
            choices[i]->Release();
        }
        CoTaskMemFree(choices);
        if (SUCCEEDED(hr)) timer = timeBeginPeriod(1)==TIMERR_NOERROR;
        return hr;
    }

    HRESULT configure(IMFActivate* a, UINT bitrate) {
        CHECK(a->ActivateObject(IID_PPV_ARGS(&encoder)));
        ComPtr<IMFAttributes> attr;
        CHECK(encoder->GetAttributes(&attr));
        CHECK(attr->SetUINT32(MF_TRANSFORM_ASYNC_UNLOCK,TRUE));
        const GUID latency={STATIC_CODECAPI_AVLowLatencyMode};
        attr->SetUINT32(latency,TRUE);
        CHECK(encoder.As(&events));
        ComPtr<ICodecAPI> api;
        if (SUCCEEDED(encoder.As(&api))) {
            VARIANT v{};
            v.vt=VT_BOOL; v.boolVal=VARIANT_TRUE;
            api->SetValue(&latency,&v);
            v.vt=VT_UI4; v.ulVal=0;
            const GUID noB={STATIC_CODECAPI_AVEncMPVDefaultBPictureCount};
            api->SetValue(&noB,&v);
        }
        for (bool output : {true,false}) {
            ComPtr<IMFMediaType> type;
            CHECK(MFCreateMediaType(&type));
            type->SetGUID(MF_MT_MAJOR_TYPE,MFMediaType_Video);
            type->SetGUID(MF_MT_SUBTYPE,output ? MFVideoFormat_H264 : MFVideoFormat_NV12);
            MFSetAttributeSize(type.Get(),MF_MT_FRAME_SIZE,width,height);
            MFSetAttributeRatio(type.Get(),MF_MT_FRAME_RATE,fps,1);
            MFSetAttributeRatio(type.Get(),MF_MT_PIXEL_ASPECT_RATIO,1,1);
            type->SetUINT32(MF_MT_INTERLACE_MODE,MFVideoInterlace_Progressive);
            if (output) {
                type->SetUINT32(MF_MT_AVG_BITRATE,bitrate);
                type->SetUINT32(MF_MT_MPEG2_PROFILE,100); // AVC High
                CHECK(encoder->SetOutputType(0,type.Get(),0));
            } else {
                CHECK(encoder->SetInputType(0,type.Get(),0));
            }
        }
        CHECK(encoder->ProcessMessage(MFT_MESSAGE_NOTIFY_BEGIN_STREAMING,0));
        return encoder->ProcessMessage(MFT_MESSAGE_NOTIFY_START_OF_STREAM,0);
    }

    HRESULT acquire() {
        DXGI_OUTDUPL_FRAME_INFO info{};
        ComPtr<IDXGIResource> resource;
        HRESULT hr=desktop->AcquireNextFrame(received ? 0 : 200,&info,&resource);
        // A newly created duplication can first report only the cursor.
        // Its texture contains no desktop yet and must not become a keyframe.
        if (SUCCEEDED(hr) && !received && !info.LastPresentTime.QuadPart) {
            desktop->ReleaseFrame();
            resource.Reset();
            hr=desktop->AcquireNextFrame(200,&info,&resource);
        }
        if (hr==DXGI_ERROR_WAIT_TIMEOUT && received) return S_FALSE;
        CHECK(hr);
        struct Release { IDXGIOutputDuplication* d; ~Release(){ d->ReleaseFrame(); } } release{desktop.Get()};
        if (!info.LastPresentTime.QuadPart) return received ? S_FALSE : E_FAIL;
        ComPtr<ID3D11Texture2D> src;
        CHECK(resource.As(&src));
        if (encoder) {
            D3D11_VIDEO_PROCESSOR_INPUT_VIEW_DESC view{};
            view.ViewDimension=D3D11_VPIV_DIMENSION_TEXTURE2D;
            ComPtr<ID3D11VideoProcessorInputView> input;
            CHECK(video->CreateVideoProcessorInputView(src.Get(),formats.Get(),&view,&input));
            D3D11_VIDEO_PROCESSOR_STREAM stream{};
            stream.Enable=TRUE;
            stream.pInputSurface=input.Get();
            CHECK(convert->VideoProcessorBlt(scaler.Get(),target.Get(),0,1,&stream));
            context->CopyResource(staging.Get(),nv12.Get());
        } else {
            context->CopyResource(staging.Get(),src.Get());
        }
        received=true;
        return S_OK;
    }

    HRESULT copy(BYTE* dst) {
        D3D11_MAPPED_SUBRESOURCE map{};
        CHECK(context->Map(staging.Get(),0,D3D11_MAP_READ,0,&map));
        const UINT stride=encoder ? width : width*4;
        const UINT rows=encoder ? height*3/2 : height;
        for (UINT y=0; y<rows; y++) {
            const BYTE* row=static_cast<BYTE*>(map.pData)+y*map.RowPitch;
            if (encoder) memcpy(dst,row,stride);
            else for (UINT x=0;x<stride;x+=4) {
                dst[x]=row[x+2]; dst[x+1]=row[x+1]; dst[x+2]=row[x]; dst[x+3]=255;
            }
            dst+=stride;
        }
        context->Unmap(staging.Get(),0);
        return S_OK;
    }

    // Bound driver waits so a non-low-latency encoder falls back to JPEG.
    HRESULT wait(bool output) {
        auto limit=GetTickCount64()+(pts>10000000 ? 100 : 500);
        while (output || !credits) {
            if (GetTickCount64()>=limit) return HRESULT_FROM_WIN32(ERROR_TIMEOUT);
            ComPtr<IMFMediaEvent> event;
            HRESULT hr=events->GetEvent(MF_EVENT_FLAG_NO_WAIT,&event);
            if (hr==MF_E_NO_EVENTS_AVAILABLE) { Sleep(1); continue; }
            CHECK(hr);
            MediaEventType kind;
            CHECK(event->GetStatus(&hr));
            CHECK(hr);
            CHECK(event->GetType(&kind));
            if (kind==METransformNeedInput) ++credits;
            if (kind==METransformHaveOutput && output) return S_OK;
            if (kind==MEError) return E_FAIL;
        }
        return S_OK;
    }

    HRESULT encode(BYTE* dst, DWORD capacity, DWORD& size) {
        CHECK(wait(false));
        ComPtr<IMFSample> sample;
        ComPtr<IMFMediaBuffer> buf;
        DWORD length=width*height*3/2;
        CHECK(MFCreateSample(&sample));
        CHECK(MFCreateMemoryBuffer(length,&buf));
        BYTE* pixels=nullptr;
        CHECK(buf->Lock(&pixels,nullptr,nullptr));
        HRESULT hr=copy(pixels);
        buf->Unlock();
        CHECK(hr);
        CHECK(buf->SetCurrentLength(length));
        CHECK(sample->AddBuffer(buf.Get()));
        sample->SetSampleTime(pts);
        sample->SetSampleDuration(10000000/fps);
        pts+=10000000/fps;
        CHECK(encoder->ProcessInput(0,sample.Get(),0));
        --credits;
        CHECK(wait(true));
        MFT_OUTPUT_DATA_BUFFER out{};
        DWORD flags=0;
        hr=encoder->ProcessOutput(0,1,&out,&flags);
        if (out.pEvents) out.pEvents->Release();
        ComPtr<IMFSample> encoded;
        encoded.Attach(out.pSample);
        CHECK(hr);
        if (!encoded) return E_FAIL;
        ComPtr<IMFMediaBuffer> bytes;
        CHECK(encoded->ConvertToContiguousBuffer(&bytes));
        CHECK(bytes->Lock(&pixels,nullptr,&size));
        if (size<=capacity) memcpy(dst,pixels,size);
        bytes->Unlock();
        return size && size<=capacity ? S_OK : E_FAIL;
    }
};

extern "C" void streamClose(Stream* stream) {
    delete stream;
    MFShutdown();
    CoUninitialize();
}
extern "C" long streamOpen(Stream** result, int x, int y, int w, int h, int width, int height, int fps, int bitrate) {
    HRESULT hr=CoInitializeEx(nullptr,COINIT_MULTITHREADED);
    CHECK(hr);
    hr=MFStartup(MF_VERSION,MFSTARTUP_LITE);
    if (FAILED(hr)) { CoUninitialize(); return hr; }
    Stream* stream=new (std::nothrow) Stream();
    if (!stream) { streamClose(nullptr); return E_OUTOFMEMORY; }
    hr=stream->open({x,y,x+w,y+h},width,height,fps,bitrate);
    if (FAILED(hr)) streamClose(stream);
    else *result=stream;
    return hr;
}
extern "C" long streamFrame(Stream* stream, BYTE* dst, DWORD capacity, int force, DWORD* size) {
    HRESULT hr=stream->acquire();
    if (hr==S_FALSE && !force) return S_FALSE;
    CHECK(hr);
    if (stream->encoder) return stream->encode(dst,capacity,*size);
    *size=stream->width*stream->height*4;
    if (*size>capacity) return E_INVALIDARG;
    return stream->copy(dst);
}
